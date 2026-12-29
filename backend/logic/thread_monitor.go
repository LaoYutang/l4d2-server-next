package logic

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrThreadTaskNotFound       = errors.New("检测任务不存在或已过期")
	ErrThreadMonitorUnavailable = errors.New("无法检测游戏主线程")
)

type ThreadTarget struct {
	PID      int    `json:"pid"`
	TID      int    `json:"tid"`
	TickRate int    `json:"tick_rate"`
	Identity string `json:"identity"`
	Quota    string `json:"quota"`
}

type ThreadMonitorSnapshot struct {
	Supported       bool          `json:"supported"`
	Reason          string        `json:"reason"`
	TaskID          string        `json:"task_id"`
	Status          string        `json:"status"`
	Message         string        `json:"message"`
	DurationSeconds int           `json:"duration_seconds"`
	IntervalMS      int           `json:"interval_ms"`
	ElapsedMS       int64         `json:"elapsed_ms"`
	StartedAt       int64         `json:"started_at"`
	Target          ThreadTarget  `json:"target"`
	Summary         ThreadStats   `json:"summary"`
	Points          []ThreadPoint `json:"points"`
	SystemCPU       *float64      `json:"system_cpu"`
	Steal           *float64      `json:"steal"`
}

type threadSource interface {
	Read() (threadCounters, error)
	Check() error
	Close() error
}

type threadMonitor struct {
	mu      sync.Mutex
	current ThreadMonitorSnapshot
	cancel  context.CancelFunc // non-nil until the source has been closed
	expiry  *time.Timer

	available func() (bool, string)
	open      func(context.Context) (threadSource, ThreadTarget, error)
}

var gameThreadMonitor = threadMonitor{available: threadMonitorAvailable, open: openThreadSource}

func StartThreadMonitor() (ThreadMonitorSnapshot, error)         { return gameThreadMonitor.start() }
func StopThreadMonitor(id string) (ThreadMonitorSnapshot, error) { return gameThreadMonitor.stop(id) }
func GetThreadMonitor(id string, after int) (ThreadMonitorSnapshot, error) {
	return gameThreadMonitor.status(id, after)
}

func idleThreadSnapshot(supported bool, reason string) ThreadMonitorSnapshot {
	return ThreadMonitorSnapshot{Status: "idle", Supported: supported, Reason: reason,
		DurationSeconds: int(threadDuration / time.Second), IntervalMS: int(threadInterval / time.Millisecond),
		Points: []ThreadPoint{}}
}

// The owner replaces whole aggregates and never edits previously published
// values. Copy the slice under the lock so HTTP encoding needs no lock.
func (m *threadMonitor) snapshotLocked(after int) ThreadMonitorSnapshot {
	s := m.current
	after = min(max(after, 0), len(s.Points))
	s.Points = append([]ThreadPoint{}, s.Points[after:]...)
	return s
}

func (m *threadMonitor) status(id string, after int) (ThreadMonitorSnapshot, error) {
	m.mu.Lock()
	if id != "" && m.current.TaskID != id {
		m.mu.Unlock()
		return ThreadMonitorSnapshot{}, ErrThreadTaskNotFound
	}
	if m.current.TaskID == "" {
		m.mu.Unlock()
		return idleThreadSnapshot(m.available()), nil
	}
	s := m.snapshotLocked(after)
	m.mu.Unlock()
	return s, nil
}

func (m *threadMonitor) start() (ThreadMonitorSnapshot, error) {
	ok, reason := m.available()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return m.snapshotLocked(0), nil
	}
	if !ok {
		return ThreadMonitorSnapshot{}, fmt.Errorf("%w：%s", ErrThreadMonitorUnavailable, reason)
	}
	if m.expiry != nil {
		m.expiry.Stop()
		m.expiry = nil
	}
	// Reserve the slot before discovery. Neither browser disconnects nor closing
	// the panel cancel the job. Only one manager owns this instance.
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.current = idleThreadSnapshot(true, "")
	m.current.TaskID = uuid.NewString()
	m.current.Status = "probing"
	m.current.Points = make([]ThreadPoint, 0, m.current.DurationSeconds)
	go m.run(ctx)
	return m.snapshotLocked(0), nil
}

func (m *threadMonitor) stop(id string) (ThreadMonitorSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == "" || m.current.TaskID != id {
		return ThreadMonitorSnapshot{}, ErrThreadTaskNotFound
	}
	if m.cancel != nil {
		m.current.Status = "stopping"
		m.cancel()
	}
	return m.snapshotLocked(0), nil
}

func (m *threadMonitor) expire(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current.TaskID == id && m.cancel == nil {
		m.current = ThreadMonitorSnapshot{}
		m.expiry = nil
	}
}

func (m *threadMonitor) run(ctx context.Context) {
	source, target, err := m.open(ctx)
	var elapsed time.Duration
	if err == nil {
		elapsed, err = m.collect(ctx, source, target)
		_ = source.Close()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current.ElapsedMS = elapsed.Milliseconds()
	switch {
	case ctx.Err() != nil:
		m.current.Status = "stopped"
	case err != nil:
		m.current.Status = "failed"
		if m.current.StartedAt != 0 {
			m.current.Status = "interrupted"
		}
		m.current.Message = err.Error()
	default:
		m.current.Status = "completed"
	}
	m.cancel()
	m.cancel = nil
	id := m.current.TaskID
	m.expiry = time.AfterFunc(30*time.Minute, func() { m.expire(id) })
}

func (m *threadMonitor) collect(ctx context.Context, source threadSource, target ThreadTarget) (time.Duration, error) {
	host := readThreadHostCPU()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	clock := threadClock{now: time.Now, wait: func(ctx context.Context, at time.Time) bool {
		timer.Reset(time.Until(at))
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return ctx.Err() == nil
		}
	}}
	initial, err := clock.read(source)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	if ctx.Err() != nil {
		m.mu.Unlock()
		return 0, nil
	}
	m.current.Status = "running"
	m.current.StartedAt = initial.at.UnixMilli()
	m.current.Target = target
	m.mu.Unlock()
	series := threadSeries{start: initial.at, prev: initial}
	series.publish = func(point ThreadPoint, summary ThreadStats, elapsed time.Duration) {
		// A late wakeup can publish several entirely missing seconds.
		// Do not re-read /proc/stat in a burst for these empty buckets.
		var cpu, steal *float64
		if point.Valid+point.Invalid != 0 {
			cpu, steal = host.percentTo(readThreadHostCPU())
		}
		m.mu.Lock()
		if point.Valid+point.Invalid != 0 {
			m.current.SystemCPU, m.current.Steal = cpu, steal
		}
		m.current.Points = append(m.current.Points, point)
		m.current.Summary = summary
		m.current.ElapsedMS = elapsed.Milliseconds()
		m.mu.Unlock()
	}
	elapsed, err := clock.sample(ctx, source, &series)
	// A stop between two scheduled observations may extend the covered
	// interval without producing another point. Recalculate using actual time.
	summary := series.total.stats(elapsed)
	cpu, steal := host.percentTo(readThreadHostCPU())
	m.mu.Lock()
	m.current.Summary = summary
	m.current.SystemCPU, m.current.Steal = cpu, steal
	m.mu.Unlock()
	return elapsed, err
}

type threadClock struct {
	now  func() time.Time
	wait func(context.Context, time.Time) bool
}

func (c threadClock) read(source threadSource) (threadSample, error) {
	before := c.now()
	x, err := source.Read()
	cost := c.now().Sub(before)
	return threadSample{at: before.Add(cost / 2), counters: x, usable: err == nil && cost <= time.Millisecond}, err
}

// Fixed monotonic deadlines avoid drift. Never issue burst reads to catch up.
// Time the actual observation, not the timer delivery or a nominal 10 ms.
func (c threadClock) sample(ctx context.Context, source threadSource, series *threadSeries) (time.Duration, error) {
	failures := 0
	var err error
	for series.slot < threadSlots {
		deadline := series.start.Add(time.Duration(series.slot+1) * threadInterval)
		if !c.wait(ctx, deadline) {
			break
		}
		next, readErr := c.read(source)
		slot := min(threadSlots, max(series.slot+1, int(next.at.Sub(series.start)/threadInterval)))
		if readErr != nil || slot/slotsPerSecond != series.slot/slotsPerSecond {
			if err = source.Check(); err != nil {
				// Do not publish values belonging to an unverified thread.
				_ = series.record(slot, threadSample{at: next.at})
				break
			}
		}
		if readErr != nil {
			failures++
		} else {
			failures = 0
		}
		if err = series.record(slot, next); err != nil {
			_ = series.record(slot, threadSample{at: next.at})
			break
		}
		if failures >= 3 {
			err = readErr
			break
		}
	}
	elapsed := min(threadDuration, c.now().Sub(series.start))
	// Include all deadlines passed during cancellation or an identity
	// check, even if there will be no next read to account for the gap.
	series.missThrough(int(elapsed / threadInterval))
	series.flush(elapsed)
	return elapsed, err
}
