// Package rightsize is increment 7.18: it turns the usage samples of one
// application into a read-only suggestion for its memory and CPU limits.
package rightsize

import (
	"fmt"
	"sort"
	"time"
)

// Status says what the suggestion is worth.
type Status string

const (
	StatusInsufficient Status = "insufficient_data"
	StatusNoChange     Status = "no_change"
	StatusOK           Status = "ok"
)

// Limits is the budget a container ran under. Zero means unknown.
type Limits struct {
	MemoryMB  int
	CPUMillis int
}

// Sample is one reading plus the limits its container started with.
type Sample struct {
	At           time.Time
	CPUMillis    int
	MemUsedBytes int64
	Limits       Limits
}

// Advice is the suggestion for one resource.
type Advice struct {
	Current     int
	Recommended int
	Observed    int // peak MiB for memory, p95 millicores for CPU
	Change      bool
}

// Result is the whole suggestion.
type Result struct {
	Status   Status
	Reason   string
	Used     int // samples taken under the current limits
	Excluded int // samples under other or unknown limits
	Span     time.Duration
	Memory   Advice
	CPU      Advice
}

// The numbers below are the owner's decisions for 7.18 (docs/ROADMAP.md).
const (
	// memoryHeadroomPct: memory is sized from the PEAK x 1.30. Going over the
	// cap kills the container, so a rare spike must be covered.
	memoryHeadroomPct = 130
	// cpuHeadroomPct: CPU is sized from p95 x 1.50. Going over the cap only
	// throttles, so a one-off burst may be ignored.
	cpuHeadroomPct = 150
	// MinSpan and MinSamples: one full daily cycle, with room for lost ticks
	// (24 h at 30 s is 2,880 samples).
	MinSpan    = 24 * time.Hour
	MinSamples = 2000
	// minChangePct: a suggestion closer than this to the current value is noise.
	minChangePct = 20

	memoryStepMiB = 32
	cpuStepMillis = 50

	// Forge's accepted range (store.ValidateResources); a suggestion outside
	// it could not be applied later.
	minMemoryMB, maxMemoryMB   = 64, 2048
	minCPUMillis, maxCPUMillis = 100, 2000
)

// Recommend suggests limits from samples. It is pure: no clock, no database.
// Only samples taken under exactly the current limits are used. A sample with
// unknown limits (the container started before they were recorded) or under a
// different budget is counted in Excluded and otherwise ignored, because usage
// measured against one cap says nothing about another.
func Recommend(samples []Sample, current Limits) Result {
	var used []Sample
	for _, s := range samples {
		if s.Limits.MemoryMB == 0 || s.Limits.CPUMillis == 0 || s.Limits != current {
			continue
		}
		used = append(used, s)
	}
	r := Result{Used: len(used), Excluded: len(samples) - len(used), Status: StatusInsufficient}
	r.Memory.Current, r.CPU.Current = current.MemoryMB, current.CPUMillis

	if len(samples) == 0 {
		r.Reason = "no samples yet: usage is recorded for containers started by this version of Forge"
		return r
	}
	if len(used) == 0 {
		r.Reason = "no samples were taken under the current limits (the limit changed since the last deploy, or the containers started before limits were recorded); redeploy and wait"
		return r
	}

	first, last := used[0].At, used[0].At
	var peakBytes int64
	cpu := make([]int, 0, len(used))
	for _, s := range used {
		if s.At.Before(first) {
			first = s.At
		}
		if s.At.After(last) {
			last = s.At
		}
		if s.MemUsedBytes > peakBytes {
			peakBytes = s.MemUsedBytes
		}
		cpu = append(cpu, s.CPUMillis)
	}
	r.Span = last.Sub(first)
	if r.Span < MinSpan {
		r.Reason = fmt.Sprintf("need at least 24 hours of samples under the current limits; have %s", r.Span.Round(time.Minute))
		return r
	}
	if len(used) < MinSamples {
		r.Reason = fmt.Sprintf("need at least %d samples under the current limits; have %d", MinSamples, len(used))
		return r
	}

	sort.Ints(cpu)
	p95 := cpu[nearestRank(len(cpu), 95)-1]

	// Integer math throughout: float rounding at an exact multiple (130.0000001
	// MiB) would round up a whole step.
	peakMiB := int((peakBytes + mibBytes - 1) / mibBytes)
	r.Memory = advise(current.MemoryMB, peakMiB, ceilDiv(peakBytes*memoryHeadroomPct, 100*mibBytes), memoryStepMiB, minMemoryMB, maxMemoryMB)
	r.CPU = advise(current.CPUMillis, p95, ceilDiv(int64(p95)*cpuHeadroomPct, 100), cpuStepMillis, minCPUMillis, maxCPUMillis)

	r.Status = StatusNoChange
	r.Reason = "within 20% of the current limits; nothing to change"
	if r.Memory.Change || r.CPU.Change {
		r.Status = StatusOK
		r.Reason = fmt.Sprintf("based on %d samples over %s", len(used), r.Span.Round(time.Minute))
	}
	return r
}

const mibBytes = 1 << 20

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

// nearestRank is the 1-based rank of the p-th percentile: ceil(p/100 x n).
// It matches the percentile the usage API reports, so the two never disagree.
func nearestRank(n, p int) int {
	rank := (p*n + 99) / 100
	if rank < 1 {
		rank = 1
	}
	return rank
}

// advise rounds want up to a step, clamps it to Forge's range, and keeps the
// current value when the difference is under minChangePct.
func advise(current, observed int, want int64, step, lo, hi int) Advice {
	rec := int(ceilDiv(want, int64(step))) * step
	if rec < lo {
		rec = lo
	}
	if rec > hi {
		rec = hi
	}
	diff := rec - current
	if diff < 0 {
		diff = -diff
	}
	a := Advice{Current: current, Recommended: current, Observed: observed}
	if current > 0 && diff*100 >= minChangePct*current {
		a.Recommended, a.Change = rec, true
	}
	return a
}
