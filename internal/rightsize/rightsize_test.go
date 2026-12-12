package rightsize

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

const mib = 1 << 20

var cur = Limits{MemoryMB: 256, CPUMillis: 500}

// series makes n samples evenly spread over span, all under limits lim.
// cpu and mem are called with the sample index so a test can shape the data.
func series(n int, span time.Duration, lim Limits, cpu func(i int) int, mem func(i int) int64) []Sample {
	out := make([]Sample, n)
	for i := range out {
		at := t0
		if n > 1 {
			at = t0.Add(span * time.Duration(i) / time.Duration(n-1))
		}
		out[i] = Sample{At: at, CPUMillis: cpu(i), MemUsedBytes: mem(i), Limits: lim}
	}
	return out
}

func flat(cpu int, memMiB int64) (func(int) int, func(int) int64) {
	return func(int) int { return cpu }, func(int) int64 { return memMiB * mib }
}

func TestSteadyAppGetsPeakAndP95WithHeadroom(t *testing.T) {
	c, m := flat(100, 100)
	r := Recommend(series(3000, 25*time.Hour, cur, c, m), cur)
	if r.Status != StatusOK {
		t.Fatalf("status %q: %s", r.Status, r.Reason)
	}
	// 100 MiB peak x 1.30 = 130 MiB, rounded up to the next 32 MiB = 160.
	if r.Memory.Recommended != 160 || !r.Memory.Change || r.Memory.Observed != 100 {
		t.Fatalf("memory %+v, want 160 (peak 100)", r.Memory)
	}
	// 100 millicores p95 x 1.50 = 150, already a multiple of 50.
	if r.CPU.Recommended != 150 || !r.CPU.Change || r.CPU.Observed != 100 {
		t.Fatalf("cpu %+v, want 150 (p95 100)", r.CPU)
	}
	if r.Used != 3000 || r.Excluded != 0 {
		t.Fatalf("used %d excluded %d", r.Used, r.Excluded)
	}
}

func TestMemoryUsesThePeakNotThePercentile(t *testing.T) {
	// One spike in 3000 samples is far above p99, but running out of memory
	// kills the container, so the peak must drive the memory suggestion.
	mem := func(i int) int64 {
		if i == 1500 {
			return 200 * mib
		}
		return 50 * mib
	}
	// A 512 MiB limit, so 288 is a real (44%) change and not ignored as noise.
	lim := Limits{MemoryMB: 512, CPUMillis: 500}
	r := Recommend(series(3000, 25*time.Hour, lim, func(int) int { return 10 }, mem), lim)
	// 200 x 1.30 = 260 -> 288 (next multiple of 32).
	if r.Memory.Recommended != 288 || r.Memory.Observed != 200 {
		t.Fatalf("memory %+v, want 288 from the 200 MiB peak", r.Memory)
	}
}

func TestCPUUsesNearestRankP95(t *testing.T) {
	// 2000 samples: rank = ceil(0.95 x 2000) = 1900. With 1900 quiet
	// samples the 1900th sorted value is quiet, so the burst is ignored...
	quiet := func(burst int) func(int) int {
		return func(i int) int {
			if i < burst {
				return 1000
			}
			return 100
		}
	}
	_, m := flat(0, 50)
	r := Recommend(series(2000, 25*time.Hour, cur, quiet(100), m), cur)
	if r.CPU.Observed != 100 || r.CPU.Recommended != 150 {
		t.Fatalf("100 burst samples (5%%): cpu %+v, want p95 100 -> 150", r.CPU)
	}
	// ...but one more burst sample moves rank 1900 into the burst.
	r = Recommend(series(2000, 25*time.Hour, cur, quiet(101), m), cur)
	if r.CPU.Observed != 1000 || r.CPU.Recommended != 1500 {
		t.Fatalf("101 burst samples: cpu %+v, want p95 1000 -> 1500", r.CPU)
	}
}

func TestNeedsAFullDayAndEnoughSamples(t *testing.T) {
	c, m := flat(100, 100)
	for name, tc := range map[string]struct {
		n    int
		span time.Duration
		want string
	}{
		"23h59m is not a day":    {3000, 24*time.Hour - time.Minute, "24"},
		"1999 samples":           {1999, 30 * time.Hour, "2000"},
		"empty":                  {0, 0, "no samples"},
		"many samples, one hour": {5000, time.Hour, "24"},
	} {
		r := Recommend(series(tc.n, tc.span, cur, c, m), cur)
		if r.Status != StatusInsufficient || !strings.Contains(r.Reason, tc.want) {
			t.Errorf("%s: status %q reason %q, want insufficient mentioning %q", name, r.Status, r.Reason, tc.want)
		}
	}
	// The boundaries themselves are enough: exactly 24h and exactly 2000.
	if r := Recommend(series(2000, 24*time.Hour, cur, c, m), cur); r.Status == StatusInsufficient {
		t.Fatalf("exactly 24h and 2000 samples must be enough: %s", r.Reason)
	}
}

func TestChangesUnderTwentyPercentAreIgnored(t *testing.T) {
	// Peak 190 MiB -> 247 -> 256, the current value: no change.
	// p95 320 -> 480 -> 500, the current value: no change.
	c, m := flat(320, 190)
	r := Recommend(series(3000, 25*time.Hour, cur, c, m), cur)
	if r.Status != StatusNoChange || r.Memory.Change || r.CPU.Change {
		t.Fatalf("status %q memory %+v cpu %+v, want no change", r.Status, r.Memory, r.CPU)
	}
	if r.Memory.Recommended != 256 || r.CPU.Recommended != 500 {
		t.Fatalf("an ignored change must report the current value: %d / %d", r.Memory.Recommended, r.CPU.Recommended)
	}

	// 12.5% lower (224 vs 256) is ignored; exactly 20% lower is acted on.
	c, m = flat(320, 168) // 168 x 1.30 = 218.4 -> 224 -> 12.5% below 256
	if r := Recommend(series(3000, 25*time.Hour, cur, c, m), cur); r.Memory.Change {
		t.Fatalf("12.5%% change must be ignored: %+v", r.Memory)
	}
	// Limit 160, suggestion 128 is exactly 20% lower: act. Peak 90 -> 117 -> 128.
	lim := Limits{MemoryMB: 160, CPUMillis: 500}
	c, m = flat(320, 90)
	if r := Recommend(series(3000, 25*time.Hour, lim, c, m), lim); !r.Memory.Change || r.Memory.Recommended != 128 {
		t.Fatalf("exactly 20%% must be acted on: %+v", r.Memory)
	}
}

func TestSamplesFromOtherLimitsAreNeverMixed(t *testing.T) {
	big := Limits{MemoryMB: 1024, CPUMillis: 2000}
	// 2500 calm samples under the current limits, 2500 hot ones under a
	// different budget. The hot ones must not raise the suggestion.
	calm := series(2500, 25*time.Hour, cur, func(int) int { return 100 }, func(int) int64 { return 100 * mib })
	hot := series(2500, 25*time.Hour, big, func(int) int { return 1800 }, func(int) int64 { return 900 * mib })
	unknown := series(100, 25*time.Hour, Limits{}, func(int) int { return 1800 }, func(int) int64 { return 900 * mib })
	r := Recommend(append(append(calm, hot...), unknown...), cur)
	if r.Used != 2500 || r.Excluded != 2600 {
		t.Fatalf("used %d excluded %d, want 2500 and 2600", r.Used, r.Excluded)
	}
	if r.Memory.Observed != 100 || r.CPU.Observed != 100 {
		t.Fatalf("hot samples leaked into the result: %+v %+v", r.Memory, r.CPU)
	}
}

func TestNoSamplesUnderTheCurrentLimitsMeansNoAdvice(t *testing.T) {
	// The operator raised the limit but has not redeployed: every sample is
	// from the old budget. Say so instead of guessing.
	old := Limits{MemoryMB: 128, CPUMillis: 500}
	c, m := flat(100, 100)
	r := Recommend(series(3000, 25*time.Hour, old, c, m), cur)
	if r.Status != StatusInsufficient || r.Used != 0 || r.Excluded != 3000 || !strings.Contains(r.Reason, "limit") {
		t.Fatalf("%+v", r)
	}
}

func TestSuggestionStaysInsideTheLimitsForgeAccepts(t *testing.T) {
	// Idle: 0 millicores and 5 MiB would suggest nothing usable. The floors
	// are the real minimums (64 MiB, 100 millicores).
	idleC, idleM := flat(0, 5)
	r := Recommend(series(3000, 25*time.Hour, cur, idleC, idleM), cur)
	if r.Memory.Recommended != 64 || r.CPU.Recommended != 100 {
		t.Fatalf("idle: %d MiB / %d millicores, want the floors 64 / 100", r.Memory.Recommended, r.CPU.Recommended)
	}
	// Heavy: 1900 MiB x 1.30 and 1800 millicores x 1.50 exceed the ceilings.
	heavy := Limits{MemoryMB: 2048, CPUMillis: 1000}
	hc, hm := flat(1800, 1900)
	r = Recommend(series(3000, 25*time.Hour, heavy, hc, hm), heavy)
	if r.Memory.Recommended != 2048 || r.CPU.Recommended != 2000 {
		t.Fatalf("heavy: %d MiB / %d millicores, want the ceilings 2048 / 2000", r.Memory.Recommended, r.CPU.Recommended)
	}
}

func TestSpanIsMeasuredOnTheSamplesThatAreUsed(t *testing.T) {
	// Old samples under another budget stretch the whole series to 30h, but
	// only 2h of data is under the current limits: not enough.
	c, m := flat(100, 100)
	other := series(3000, 28*time.Hour, Limits{MemoryMB: 512, CPUMillis: 500}, c, m)
	mine := series(3000, 2*time.Hour, cur, c, m)
	for i := range mine {
		mine[i].At = mine[i].At.Add(28 * time.Hour)
	}
	r := Recommend(append(other, mine...), cur)
	if r.Status != StatusInsufficient || r.Span > 3*time.Hour {
		t.Fatalf("status %q span %v: %s", r.Status, r.Span, r.Reason)
	}
}
