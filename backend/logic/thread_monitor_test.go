package logic

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type simulatedThread struct {
	samples int
	read    func(int) (threadCounters, error)
	check   func() error
	closed  chan struct{}
}

func (s *simulatedThread) Read() (threadCounters, error) {
	s.samples++
	if s.read != nil {
		return s.read(s.samples)
	}
	return threadCounters{Runtime: uint64(s.samples) * 8_000_000, Wait: uint64(s.samples) * 10_000, Slices: uint64(s.samples)}, nil
}
func (s *simulatedThread) Check() error {
	if s.check != nil {
		return s.check()
	}
	return nil
}
func (s *simulatedThread) Close() error {
	if s.closed != nil {
		close(s.closed)
	}
	return nil
}

func TestThreadThresholdsAndWeightedAverage(t *testing.T) {
	var d threadDistribution
	// The thresholds are inclusive even if two readings round to the same display value.
	for _, run := range []uint64{7999999, 8000000, 9499999, 9500000} {
		d.add(10000000, run)
	}
	s := d.stats(40 * time.Millisecond)
	if s.GE80Count != 3 || s.GE95Count != 1 || *s.GE80Ratio != 75 || *s.GE95Ratio != 25 || *s.P95CPU != 95 {
		t.Fatalf("bad boundaries: %+v", s)
	}

	var totals threadDistribution
	totals.add(12000000, 12000000)
	totals.add(8000000, 0)
	got := totals.stats(20 * time.Millisecond)
	if *got.AvgCPU != 60 || got.CoveragePercent != 100 || *got.GE95Ratio != 50 {
		t.Fatalf("expected time weighted CPU, count weighted thresholds: %+v", got)
	}
	totals.add(10000000, 11000000)
	got = totals.stats(30 * time.Millisecond)
	if got.Overruns != 1 || *got.AvgCPU != 76.67 || *got.PeakCPU != 100 {
		t.Fatal("lost delayed kernel accounting")
	}
}

func TestThreadSeriesUnequalSamples(t *testing.T) {
	start := time.Now()
	var points []ThreadPoint
	var summary ThreadStats
	series := threadSeries{start: start, prev: threadSample{at: start, usable: true}, publish: func(p ThreadPoint, s ThreadStats, _ time.Duration) {
		points = append(points, p)
		summary = s
	}}
	// One full second below both thresholds, then 5 valid high samples and a gap.
	var cpu uint64
	for i := 1; i <= 105; i++ {
		if i <= 100 {
			cpu += 7500000
		} else {
			cpu += 9500000
		}
		err := series.record(i, threadSample{at: start.Add(time.Duration(i) * threadInterval), usable: true, counters: threadCounters{Runtime: cpu}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := series.record(302, threadSample{at: start.Add(302 * threadInterval), usable: true, counters: threadCounters{Runtime: cpu}}); err != nil {
		t.Fatal(err)
	}
	series.flush(302 * threadInterval)
	if len(points) != 4 || *points[1].GE95Ratio != 100 || points[2].Missed != 100 || points[2].AvgCPU != nil || points[2].GE80Ratio != nil || points[2].P95CPU != nil || points[2].WaitMSPerSecond != nil || points[3].Invalid != 1 || points[3].Missed != 1 {
		t.Fatalf("gap mishandled: %+v", points)
	}
	if summary.Valid != 105 || summary.Missed != 196 || summary.Invalid != 1 || *summary.GE95Ratio != 4.76 || *summary.P95CPU != 75 || summary.CoveragePercent != 34.77 {
		t.Fatalf("incorrect full run: %+v", summary)
	}
}

func TestThreadActualElapsedAndInvalidBoundaries(t *testing.T) {
	start := time.Now()
	s := threadSeries{start: start, prev: threadSample{at: start, usable: true}}
	var cpu uint64
	at := start
	for i, v := range []struct {
		interval time.Duration
		run      uint64
	}{
		{10800 * time.Microsecond, 8500000}, // below 80%, not 85%
		{9200 * time.Microsecond, 8800000},  // above 95%, not 88%
		{8 * time.Millisecond, 6400000},
		{12 * time.Millisecond, 9600000},
		{8*time.Millisecond - 1, 0},
		{12*time.Millisecond + 1, 0},
		{10 * time.Millisecond, 20000001},
	} {
		cpu += v.run
		at = at.Add(v.interval)
		if err := s.record(i+1, threadSample{at: at, counters: threadCounters{Runtime: cpu}, usable: true}); err != nil {
			t.Fatal(err)
		}
	}
	if s.total.valid != 4 || s.total.invalid != 3 || s.total.ge95 != 1 || s.total.ge80 != 3 {
		t.Fatalf("accepted=%d rejected=%d ge80=%d ge95=%d", s.total.valid, s.total.invalid, s.total.ge80, s.total.ge95)
	}
	if err := s.record(8, threadSample{at: at.Add(threadInterval), usable: true}); !errors.Is(err, errThreadIdentity) {
		t.Fatalf("counter reset: %v", err)
	}
}

func TestThreadClockFullDuration(t *testing.T) {
	// Exercise all 30,000 deadlines without sleeping, Docker or game processes.
	now := time.Now()
	clock := threadClock{now: func() time.Time { return now }, wait: func(_ context.Context, at time.Time) bool { now = at; return true }}
	source := &simulatedThread{}
	initial, _ := clock.read(source)
	var final ThreadStats
	seq := 0
	s := threadSeries{start: now, prev: initial, publish: func(p ThreadPoint, total ThreadStats, elapsed time.Duration) {
		seq++
		if p.Seq != seq || elapsed != time.Duration(seq)*time.Second || p.Valid != 100 || *p.AvgCPU != 80 || *p.GE80Ratio != 100 || *p.GE95Ratio != 0 {
			t.Fatalf("second %d: %+v", seq, p)
		}
		final = total
	}}
	elapsed, err := clock.sample(context.Background(), source, &s)
	if err != nil || elapsed != 300*time.Second || seq != 300 || final.Valid != 30000 || source.samples != 30001 || final.CoveragePercent != 100 {
		t.Fatalf("duration=%s points=%d valid=%d reads=%d err=%v", elapsed, seq, final.Valid, source.samples, err)
	}
}

func TestThreadClockFaultsAndExit(t *testing.T) {
	now := time.Now()
	clock := threadClock{now: func() time.Time { return now }, wait: func(_ context.Context, at time.Time) bool { now = at; return true }}
	source := &simulatedThread{}
	source.read = func(n int) (threadCounters, error) {
		if n == 3 {
			now = now.Add(2 * time.Millisecond)
		}
		if n == 6 || n >= 10 {
			return threadCounters{}, errThreadSchedstat
		}
		return threadCounters{Runtime: uint64(n) * 8000000}, nil
	}
	initial, _ := clock.read(source)
	var final ThreadStats
	s := threadSeries{start: now, prev: initial, publish: func(p ThreadPoint, total ThreadStats, _ time.Duration) { final = total }}
	_, err := clock.sample(context.Background(), source, &s)
	// Bad reads at 3,6 invalidate adjacent intervals. Three consecutive failures interrupt.
	if !errors.Is(err, errThreadSchedstat) || final.Valid != 4 || final.Invalid != 7 || source.samples != 12 {
		t.Fatalf("valid=%d invalid=%d reads=%d err=%v", final.Valid, final.Invalid, source.samples, err)
	}

	source = &simulatedThread{check: func() error { return errThreadIdentity }}
	initial, _ = clock.read(source)
	s = threadSeries{start: now, prev: initial, publish: func(_ ThreadPoint, total ThreadStats, _ time.Duration) { final = total }}
	_, err = clock.sample(context.Background(), source, &s)
	if !errors.Is(err, errThreadIdentity) || final.Valid != 99 {
		t.Fatalf("identity change: %v, valid=%d", err, final.Valid)
	}
}

func TestThreadHostCPUDeltas(t *testing.T) {
	first := parseThreadHostCPU("cpu  30 0 10 40 10 0 0 10 200 0")
	last := parseThreadHostCPU("cpu  50 0 20 90 20 0 0 20 400 0")
	cpu, steal := first.percentTo(last)
	if *cpu != 30 || *steal != 10 {
		t.Fatalf("cpu=%v steal=%v", *cpu, *steal)
	}
	for _, bad := range []threadHostCPU{first, {}, parseThreadHostCPU("cpu ? 1 2 3 4 5 6 7")} {
		if a, b := first.percentTo(bad); a != nil || b != nil {
			t.Fatal("unknown counters must be null")
		}
	}
}

func awaitThreadTask(t *testing.T, m *threadMonitor, want string) ThreadMonitorSnapshot {
	t.Helper()
	timeout := time.Now().Add(5 * time.Second)
	for {
		s, err := m.status("", 0)
		if err != nil {
			t.Fatal(err)
		}
		if s.Status == want {
			return s
		}
		if time.Now().After(timeout) {
			t.Fatalf("timed out waiting for %s, got %s: %s", want, s.Status, s.Message)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestThreadTaskConcurrentStartStopAndExpiry(t *testing.T) {
	var opens atomic.Int32
	release := make(chan struct{})
	closed := make(chan struct{})
	m := &threadMonitor{available: func() (bool, string) { return true, "" }, open: func(ctx context.Context) (threadSource, ThreadTarget, error) {
		opens.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ThreadTarget{}, ctx.Err()
		}
		return &simulatedThread{closed: closed}, ThreadTarget{PID: 45, TID: 45}, nil
	}}
	first, err := m.start()
	if err != nil || first.Status != "probing" || first.IntervalMS != 10 || first.DurationSeconds != 300 {
		t.Fatal(first, err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			other, e := m.start()
			if e != nil || other.TaskID != first.TaskID {
				t.Errorf("duplicate task %s", other.TaskID)
			}
		})
	}
	wg.Wait()
	close(release)
	awaitThreadTask(t, m, "running")
	if _, e := m.stop("wrong"); !errors.Is(e, ErrThreadTaskNotFound) {
		t.Fatal("a stale stop must not affect the active run")
	}
	for range 10 {
		wg.Go(func() { _, _ = m.status(first.TaskID, 0); _, _ = m.stop(first.TaskID) })
	}
	wg.Wait()
	final := awaitThreadTask(t, m, "stopped")
	select {
	case <-closed:
	default:
		t.Fatal("published terminal state before closing")
	}
	if opens.Load() != 1 || final.Target.TID != 45 {
		t.Fatalf("opens=%d, target=%+v", opens.Load(), final.Target)
	}
	m.expire("older")
	if _, e := m.status(first.TaskID, 0); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	m.expiry.Stop()
	m.mu.Unlock()
	m.expire(first.TaskID)
	if _, e := m.status(first.TaskID, 0); !errors.Is(e, ErrThreadTaskNotFound) {
		t.Fatal("expected expired task")
	}
	awaitThreadTask(t, m, "idle")
}

func TestThreadTaskUnavailableAndProbeFailure(t *testing.T) {
	m := &threadMonitor{available: func() (bool, string) { return false, "Linux only" }}
	idle, _ := m.status("", 0)
	if idle.Supported || idle.Reason == "" {
		t.Fatal(idle)
	}
	if _, err := m.start(); !errors.Is(err, ErrThreadMonitorUnavailable) {
		t.Fatal(err)
	}
	m.available = func() (bool, string) { return true, "" }
	m.open = func(context.Context) (threadSource, ThreadTarget, error) {
		return nil, ThreadTarget{}, errThreadPermission
	}
	_, _ = m.start()
	if s := awaitThreadTask(t, m, "failed"); s.Message == "" || s.StartedAt != 0 {
		t.Fatal(s)
	}
	m.mu.Lock()
	m.expiry.Stop()
	m.mu.Unlock()
}

func TestThreadSeriesWaitAndLateBoundary(t *testing.T) {
	start := time.Now()
	var point ThreadPoint
	var summary ThreadStats
	s := threadSeries{start: start, prev: threadSample{at: start, usable: true}, publish: func(p ThreadPoint, total ThreadStats, _ time.Duration) {
		point, summary = p, total
	}}
	for i := 1; i <= 101; i++ {
		at := time.Duration(i) * threadInterval
		if i == 100 {
			at += 1500 * time.Microsecond
		}
		if err := s.record(i, threadSample{at: start.Add(at), usable: true}); err != nil {
			t.Fatal(err)
		}
	}
	s.flush(101 * threadInterval)
	if point.Seq != 2 || point.CoveragePercent != 100 || summary.WaitMSPerSecond != nil {
		t.Fatalf("partial second with unknown wait: %+v", point)
	}
}

func TestThreadWaitAcrossGapAndRollback(t *testing.T) {
	start := time.Now()
	s := threadSeries{start: start, prev: threadSample{at: start, usable: true}}
	sample := func(i int, wait uint64, usable bool) error {
		return s.record(i, threadSample{at: start.Add(time.Duration(i) * threadInterval), usable: usable, counters: threadCounters{Wait: wait}})
	}
	if sample(1, 10000, true) != nil || sample(6, 10000, true) != nil || sample(7, 50010000, true) != nil {
		t.Fatal("could not submit observations")
	}
	// Only 20 ms of CPU windows are valid, but all 70 ms are visible to the cumulative wait counter.
	stats := s.total.stats(70 * time.Millisecond)
	if stats.Valid != 2 || stats.Missed != 4 || stats.WaitMSPerSecond == nil || *stats.WaitMSPerSecond != 714.43 {
		t.Fatalf("lost or double-counted wait on a gap: %+v", stats)
	}
	if sample(8, 0, false) != nil || !errors.Is(sample(9, 0, true), errThreadIdentity) {
		t.Fatal("missed counter reset after failed read")
	}
}

func TestThreadStopOrExitDuringGap(t *testing.T) {
	for _, stop := range []bool{true, false} {
		now := time.Now()
		start := now
		clock := threadClock{now: func() time.Time { return now }, wait: func(_ context.Context, at time.Time) bool {
			now = at
			if at.Sub(start) > time.Second {
				now = start.Add(3 * time.Second)
				return !stop
			}
			return true
		}}
		source := &simulatedThread{check: func() error {
			if now.Sub(start) > time.Second {
				return errThreadIdentity
			}
			return nil
		}}
		initial, _ := clock.read(source)
		var points []ThreadPoint
		var summary ThreadStats
		s := threadSeries{start: start, prev: initial, publish: func(p ThreadPoint, total ThreadStats, _ time.Duration) {
			points = append(points, p)
			summary = total
		}}
		elapsed, err := clock.sample(context.Background(), source, &s)
		if (stop && err != nil) || (!stop && !errors.Is(err, errThreadIdentity)) || elapsed != 3*time.Second || len(points) != 3 || points[1].Missed != 100 || points[2].AvgCPU != nil || summary.Valid != 100 || summary.Missed+summary.Invalid != 200 || summary.CoveragePercent != 33.33 {
			t.Fatalf("stop=%v elapsed=%v err=%v summary=%+v points=%v", stop, elapsed, err, summary, len(points))
		}
	}
}

func TestThreadCancelProbeAndReplaceReport(t *testing.T) {
	m := &threadMonitor{available: func() (bool, string) { return true, "" }, open: func(ctx context.Context) (threadSource, ThreadTarget, error) {
		<-ctx.Done()
		return nil, ThreadTarget{}, ctx.Err()
	}}
	first, _ := m.start()
	if _, err := m.stop(first.TaskID); err != nil {
		t.Fatal(err)
	}
	awaitThreadTask(t, m, "stopped")
	second, _ := m.start()
	if first.TaskID == second.TaskID {
		t.Fatal("reused task")
	}
	if _, err := m.stop(first.TaskID); !errors.Is(err, ErrThreadTaskNotFound) {
		t.Fatal("stale task stopped new probe")
	}
	m.expire(first.TaskID)
	if _, err := m.stop(second.TaskID); err != nil {
		t.Fatal(err)
	}
	awaitThreadTask(t, m, "stopped")
	m.mu.Lock()
	m.expiry.Stop()
	m.current.Points = []ThreadPoint{{Seq: 1}, {Seq: 2}}
	m.mu.Unlock()
	delta, err := m.status(second.TaskID, 1)
	if err != nil || len(delta.Points) != 1 || delta.Points[0].Seq != 2 {
		t.Fatal("wrong cursor", delta, err)
	}
	delta.Points[0].Seq = 42
	full, _ := m.status("", 0)
	if len(full.Points) != 2 || full.Points[1].Seq != 2 {
		t.Fatal("snapshot mutated published points")
	}
	empty, _ := m.status(second.TaskID, 2)
	if empty.Points == nil || len(empty.Points) != 0 {
		t.Fatal("expected empty point array")
	}
}
