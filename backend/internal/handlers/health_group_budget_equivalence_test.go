package handlers

import (
	"math/rand"
	"slices"
	"testing"
	"time"
)

// The reference deliberately retains the previous sorting semantics.
func sortedWindowWithinBudget(w *healthGroupWindow, units int, limit time.Duration, afterPlan bool) bool {
	if w.n == 0 {
		return limit >= 0
	}
	var holds, commits [16]time.Duration
	for i, v := range w.samples[:w.n] {
		hold := v.hold
		if afterPlan {
			hold = max(0, hold-v.preflight)
		}
		holds[i] = hold + v.history*time.Duration(max(0, units-v.units))/time.Duration(v.units)
		commits[i] = v.commit
	}
	slices.Sort(holds[:w.n])
	slices.Sort(commits[:w.n])
	rank := (w.n*3+3)/4 - 1
	return holds[rank] <= limit && commits[rank] <= groupCommitBudget
}

func TestHealthGroupBudgetThresholdEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for range 512 {
		var w healthGroupWindow
		for range rng.Intn(33) {
			w.add(healthGroupTiming{
				units:     1 + rng.Intn(512),
				hold:      time.Duration(1+rng.Intn(32)) * time.Millisecond,
				commit:    time.Duration(rng.Intn(17)) * time.Millisecond,
				history:   time.Duration(rng.Intn(8)) * time.Millisecond,
				preflight: time.Duration(rng.Intn(12)) * time.Millisecond,
			})
		}
		for _, afterPlan := range []bool{false, true} {
			for _, units := range []int{1, 128, 256, 512, 1024} {
				for _, limit := range []time.Duration{-time.Nanosecond, 0, 12 * time.Millisecond, 24 * time.Millisecond, 32 * time.Millisecond} {
					want := sortedWindowWithinBudget(&w, units, limit, afterPlan)
					if got := w.withinBudget(units, limit, afterPlan); got != want {
						t.Fatalf("n=%d units=%d limit=%v afterPlan=%t got=%t want=%t", w.n, units, limit, afterPlan, got, want)
					}
				}
			}
		}
	}
}
