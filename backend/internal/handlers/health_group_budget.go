package handlers

import "time"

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

// A nearest-rank P75 is within a bound exactly when at least ceil(3n/4)
// samples are within it. Count violations for both constraints in one pass
// rather than sorting four temporary arrays under the admission mutex.
func (w *healthGroupWindow) withinBudget(units int, remainingBudget time.Duration, afterPlan bool) bool {
	if w.n == 0 {
		return remainingBudget >= 0
	}
	allowed := w.n / 4
	holdFailures, commitFailures := 0, 0
	for i := 0; i < w.n; i++ {
		v := w.samples[i]
		hold := v.hold
		if afterPlan {
			hold = max(0, hold-v.preflight)
		}
		hold += v.history * time.Duration(max(0, units-v.units)) / time.Duration(v.units)
		if hold > remainingBudget {
			holdFailures++
		}
		if v.commit > groupCommitBudget {
			commitFailures++
		}
		if holdFailures > allowed || commitFailures > allowed {
			return false
		}
	}
	return true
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
	// Preflight already performed is excluded from the remaining lock cost.
	remainingBudget := groupLockBudget - elapsed - time.Millisecond
	return b.solo.withinBudget(combined, remainingBudget, afterPlan) &&
		b.group.withinBudget(combined, remainingBudget, afterPlan)
}
func (a *healthWriteAdmission) observeGroupCost(group bool, t healthGroupTiming) {
	a.mu.Lock()
	a.groupBudget.observe(time.Now(), group, t)
	a.mu.Unlock()
}
