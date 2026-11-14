package main

import "testing"

func TestStatsPercentiles(t *testing.T) {
	us := make([]int64, 1000)
	for i := range us {
		us[i] = int64(1000 - i) // 1000..1 µs, shuffled order on purpose
	}
	s := stats(us)
	check := func(name string, got, want float64) {
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("min", s.MinMs, 0.001)
	check("max", s.MaxMs, 1.0)
	check("p50", s.P50Ms, 0.5)
	check("p90", s.P90Ms, 0.9)
	check("p99", s.P99Ms, 0.99)
	check("p99.9", s.P999Ms, 0.999)
	check("avg", s.AvgMs, 0.5005)
	if s.Samples != 1000 {
		t.Errorf("samples %d", s.Samples)
	}
	if e := stats(nil); e.Samples != 0 {
		t.Error("empty stats")
	}
}
