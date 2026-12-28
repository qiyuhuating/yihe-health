package handlers

import (
	"testing"
	"time"
)

func BenchmarkHealthGroupBudgetFits(b *testing.B) {
	now := time.Now()
	var budget healthGroupBudget
	for i := range 16 {
		timing := healthGroupTiming{
			units:     128 + i*8,
			hold:      time.Duration(6+i%5) * time.Millisecond,
			commit:    time.Duration(2+i%4) * time.Millisecond,
			history:   time.Duration(1+i%3) * time.Millisecond,
			preflight: time.Millisecond,
		}
		budget.observe(now, false, timing)
		budget.observe(now, true, timing)
	}
	b.ReportAllocs()
	b.ResetTimer()
	accepted := 0
	for i := range b.N {
		if budget.fits(now, 128, 256+i%8*32, time.Duration(i%8)*time.Millisecond, i%2 == 0) {
			accepted++
		}
	}
	if accepted == 0 {
		b.Fatal("benchmark never admitted a group")
	}
}
