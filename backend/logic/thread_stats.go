package logic

import (
	"math"
	"time"
)

const (
	threadInterval = 10 * time.Millisecond
	threadDuration = 5 * time.Minute
	threadSlots    = int(threadDuration / threadInterval)
	slotsPerSecond = int(time.Second / threadInterval)
)

// A missing percentage is distinct from an idle thread.
type ThreadStats struct {
	AvgCPU          *float64 `json:"avg_cpu"`
	P95CPU          *float64 `json:"p95_cpu"`
	PeakCPU         *float64 `json:"peak_cpu"`
	GE80Ratio       *float64 `json:"ge80_ratio"`
	GE95Ratio       *float64 `json:"ge95_ratio"`
	GE80Count       int      `json:"ge80_count"`
	GE95Count       int      `json:"ge95_count"`
	Valid           int      `json:"valid"`
	Invalid         int      `json:"invalid"`
	Missed          int      `json:"missed"`
	Overruns        int      `json:"overruns"`
	WaitMSPerSecond *float64 `json:"wait_ms_per_second"`
	CoveragePercent float64  `json:"coverage_percent"`
}

type ThreadPoint struct {
	Seq int `json:"seq"`
	ThreadStats
}

// 0.01% resolution, at most 30,000 entries in any bin. Both the per-second and
// whole-run histograms are private to the sampler and discarded when it exits.
type threadDistribution struct {
	valid, invalid, missed, overruns int
	ge80, ge95                       int
	elapsed, run                     uint64
	peak                             int
	first, last                      threadSample
	bins                             [10001]uint16
}

// Run queue delay is charged when a task gets the CPU. A single charge
// may represent several windows, including a gap. Use the full observed
// span for this counter, independently from the valid CPU histogram.
func (d *threadDistribution) observe(sample threadSample) {
	if !sample.usable {
		return
	}
	if !d.first.usable {
		d.first = sample
	}
	d.last = sample
}

func (d *threadDistribution) add(elapsed, run uint64) {
	d.valid++
	d.elapsed += elapsed
	d.run += run
	if run*100 >= elapsed*80 {
		d.ge80++
	}
	if run*100 >= elapsed*95 {
		d.ge95++
	}
	// schedstat accounting may straddle read boundaries. Cap only the
	// displayed distribution, not the CPU time contributing to the mean.
	if run > elapsed {
		d.overruns++
	}
	bp := int(min(run, elapsed) * 10000 / elapsed)
	d.peak = max(d.peak, bp)
	d.bins[bp]++
}

func threadValue(x float64) *float64 {
	n := math.Round(x*100) / 100
	return &n
}

func (d *threadDistribution) stats(span time.Duration) ThreadStats {
	s := ThreadStats{Valid: d.valid, Invalid: d.invalid, Missed: d.missed, Overruns: d.overruns, GE80Count: d.ge80, GE95Count: d.ge95}
	if d.valid == 0 {
		return s
	}
	if span > 0 {
		s.CoveragePercent = min(100, math.Round(10000*float64(d.elapsed)/float64(span))/100)
	}
	s.AvgCPU = threadValue(min(100, 100*float64(d.run)/float64(d.elapsed)))
	// An all-zero cumulative counter cannot distinguish lack of kernel
	// accounting from an actual lack of contention.
	if dt := d.last.at.Sub(d.first.at); dt > 0 && d.last.counters.Wait > 0 {
		if wait := d.last.counters.Wait - d.first.counters.Wait; wait <= uint64(dt) {
			s.WaitMSPerSecond = threadValue(1000 * float64(wait) / float64(dt))
		}
	}
	s.GE80Ratio = threadValue(100 * float64(d.ge80) / float64(d.valid))
	s.GE95Ratio = threadValue(100 * float64(d.ge95) / float64(d.valid))
	s.PeakCPU = threadValue(float64(d.peak) / 100)
	rank := (95*d.valid + 99) / 100
	for i, n := range d.bins[:] {
		rank -= int(n)
		if rank <= 0 {
			s.P95CPU = threadValue(float64(i) / 100)
			break
		}
	}
	return s
}

type threadCounters struct{ Runtime, Wait, Slices uint64 }

type threadSample struct {
	at       time.Time
	counters threadCounters
	usable   bool
}

// Samples are assigned to the second of their planned deadline. A late read
// consumes one slot, while every skipped deadline becomes a separate miss.
// Never split one long delta across multiple windows or bridge a failed read.
type threadSeries struct {
	start         time.Time
	prev          threadSample
	slot          int
	published     time.Duration
	second, total threadDistribution
	publish       func(ThreadPoint, ThreadStats, time.Duration)
}

func (s *threadSeries) missThrough(slot int) {
	for s.slot < slot {
		s.slot++
		s.second.missed++
		s.total.missed++
		if s.slot%slotsPerSecond == 0 {
			s.flush(time.Duration(s.slot) * threadInterval)
		}
	}
}

func (s *threadSeries) record(slot int, next threadSample) error {
	prev := s.prev
	delta := next.at.Sub(prev.at)
	gap := slot-s.slot > 1
	if s.slot == 0 {
		s.total.observe(prev)
	}
	// Compare with the last reliable read even after a transient failure.
	last := s.total.last
	a, b := prev.counters, next.counters
	if last.usable && next.usable && (b.Runtime < last.counters.Runtime || b.Wait < last.counters.Wait || b.Slices < last.counters.Slices) {
		return errThreadIdentity
	}
	s.missThrough(slot - 1)
	if !gap {
		s.second.observe(prev)
	}
	s.second.observe(next)
	s.total.observe(next)
	valid := prev.usable && next.usable && !gap && delta >= 8*time.Millisecond && delta <= 12*time.Millisecond
	// Very large jumps cannot be assigned to this interval reliably.
	if valid && b.Runtime-a.Runtime <= 2*uint64(delta) {
		s.second.add(uint64(delta), b.Runtime-a.Runtime)
		s.total.add(uint64(delta), b.Runtime-a.Runtime)
	} else {
		s.second.invalid++
		s.total.invalid++
	}
	s.slot, s.prev = slot, next
	if slot%slotsPerSecond == 0 {
		s.flush(min(threadDuration, next.at.Sub(s.start)))
	}
	return nil
}

func (s *threadSeries) flush(elapsed time.Duration) {
	if s.second.valid+s.second.invalid+s.second.missed == 0 {
		return
	}
	seq := (s.slot + slotsPerSecond - 1) / slotsPerSecond
	span := elapsed - s.published
	s.published = elapsed
	s.publish(ThreadPoint{Seq: seq, ThreadStats: s.second.stats(span)}, s.total.stats(elapsed), elapsed)
	s.second = threadDistribution{}
}
