package handlers

import (
	"slices"
	"time"
)

// The controller is local to one admission domain. It never delays a request
// or changes MySQL durability. A group is a bounded optional optimization.
const (
	groupLockBudget      = 25 * time.Millisecond
	groupCommitBudget    = 12 * time.Millisecond
	groupCooldown        = 150 * time.Millisecond
	groupMeasurementTTL  = 2 * time.Second
	groupMinObservations = 8
)

type healthGroupTiming struct {
	units                            int
	hold, commit, history, preflight time.Duration
}
type healthGroupWindow struct {
	samples [16]healthGroupTiming
	n, next int
}

func (w *healthGroupWindow) add(v healthGroupTiming) {
	w.samples[w.next] = v
	w.next = (w.next + 1) % len(w.samples)
	w.n = min(w.n+1, len(w.samples))
}
func (w *healthGroupWindow) quantile(f func(healthGroupTiming) time.Duration) time.Duration {
	if w.n == 0 {
		return 0
	}
	var values [16]time.Duration
	for i := 0; i < w.n; i++ {
		values[i] = f(w.samples[i])
	}
	slices.Sort(values[:w.n])
	return values[(w.n*3+3)/4-1]
}

type healthGroupBudget struct {
	solo, group                       healthGroupWindow
	blockedUntil, lastGroup, lastSolo time.Time
	active                            int
}

func (b *healthGroupBudget) observe(now time.Time, group bool, v healthGroupTiming) {
	if v.units <= 0 || v.hold <= 0 || v.commit < 0 {
		return
	}
	if group {
		if now.Sub(b.lastGroup) > groupMeasurementTTL {
			b.group = healthGroupWindow{}
		}
		b.group.add(v)
		b.lastGroup = now
	} else {
		if now.Sub(b.lastSolo) > groupMeasurementTTL {
			b.solo = healthGroupWindow{}
		}
		b.solo.add(v)
		b.lastSolo = now
	}
	if v.hold > groupLockBudget || v.commit > groupCommitBudget {
		b.blockedUntil = now.Add(groupCooldown)
	}
}
func (b *healthGroupBudget) allow(now time.Time, leader, combined int) bool {
	return b.active == 0 && b.fits(now, leader, combined, 0, false)
}

// Work units include rows and canonical payload bytes. Before and after
// preflight, compare the elapsed lock time plus remaining measured work with
// the same budget. Preflight already performed is not counted a second time.
func (b *healthGroupBudget) fits(now time.Time, leader, combined int, elapsed time.Duration, afterPlan bool) bool {
	if b.solo.n < groupMinObservations || now.Sub(b.lastSolo) > groupMeasurementTTL || now.Before(b.blockedUntil) || leader <= 0 || combined <= leader || elapsed >= groupLockBudget {
		return false
	}
	if !b.lastGroup.IsZero() && now.Sub(b.lastGroup) > groupMeasurementTTL {
		b.group = healthGroupWindow{}
	}
	remaining := func(v healthGroupTiming, units int) time.Duration {
		hold := v.hold
		if afterPlan {
			hold = max(0, hold-v.preflight)
		}
		// Additional payload work scales with measured encode+INSERT time; other
		// lock-held work is conservatively not scaled down for small requests.
		return hold + v.history*time.Duration(max(0, units-v.units))/time.Duration(v.units)
	}
	soloPrediction := b.solo.quantile(func(v healthGroupTiming) time.Duration { return remaining(v, combined) })
	groupPrediction := b.group.quantile(func(v healthGroupTiming) time.Duration { return remaining(v, combined) })
	return elapsed+max(soloPrediction, groupPrediction)+time.Millisecond <= groupLockBudget && b.solo.quantile(func(v healthGroupTiming) time.Duration { return v.commit }) <= groupCommitBudget && b.group.quantile(func(v healthGroupTiming) time.Duration { return v.commit }) <= groupCommitBudget
}
func (a *healthWriteAdmission) observeGroupCost(group bool, t healthGroupTiming) {
	a.mu.Lock()
	a.groupBudget.observe(time.Now(), group, t)
	a.mu.Unlock()
}
