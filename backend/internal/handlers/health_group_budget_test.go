package handlers

import (
	"testing"
	"time"
)

func TestHealthGroupBudgetMeasuredCosts(t *testing.T) {
	now := time.Now()
	var b healthGroupBudget
	fast := healthGroupTiming{units: 128, hold: 9 * time.Millisecond, commit: 3 * time.Millisecond, history: 2 * time.Millisecond, preflight: 2 * time.Millisecond}
	for i := 0; i < groupMinObservations-1; i++ {
		b.observe(now, false, fast)
	}
	if b.allow(now, 128, 256) {
		t.Fatal("cold controller allowed group")
	}
	b.observe(now, false, fast)
	if !b.allow(now, 128, 256) {
		t.Fatal("low cost group denied")
	}
	if b.allow(now, 128, 2048) {
		t.Fatal("large encoded work ignored")
	}
	b.active = 1
	if b.allow(now, 128, 256) {
		t.Fatal("parallel group admitted")
	}
	b.active = 0
	slow := healthGroupTiming{units: 256, hold: 28 * time.Millisecond, commit: 15 * time.Millisecond, history: 5 * time.Millisecond}
	b.observe(now, true, slow)
	if b.allow(now.Add(time.Second), 128, 256) {
		t.Fatal("observed group tail ignored")
	}
	if b.allow(now.Add(3*time.Second), 128, 256) {
		t.Fatal("stale solo samples admitted group")
	}
	for range groupMinObservations {
		b.observe(now.Add(3*time.Second), false, fast)
	}
	if !b.allow(now.Add(3*time.Second), 128, 256) {
		t.Fatal("stale group prevented bounded reprobe")
	}
	if b.fits(now.Add(3*time.Second), 128, 256, 24*time.Millisecond, true) {
		t.Fatal("elapsed lock time ignored")
	}
	if !b.fits(now.Add(3*time.Second), 128, 256, 3*time.Millisecond, true) {
		t.Fatal("cheap preflight denied")
	}
}
