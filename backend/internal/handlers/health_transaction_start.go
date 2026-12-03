package handlers

import (
	"context"
	"time"
)

// Experimental transaction-start budget, independent of device/owner
// reservations. Waiting never holds a SQL connection or database row lock.
// Zero disables the gate; a positive configured gate can be resized without revoking permits.
const transactionStartWait = 75 * time.Millisecond

type healthStartWaiter struct {
	device  string
	ctx     context.Context
	ready   chan struct{}
	granted bool
}

func (a *healthWriteAdmission) dispatchHealthStartsLocked() {
	limit := int(a.transactionLimit.Load())
	if limit == 0 || len(a.transactionWaiters) == 0 {
		return
	}
	pending := a.transactionWaiters[:0]
	for _, w := range a.transactionWaiters {
		if w.ctx.Err() != nil || a.urgent[w.device] != 0 {
			close(w.ready)
			continue
		}
		if len(a.transactionPermits) < limit {
			a.grantHealthStartLocked(w.device)
			w.granted = true
			close(w.ready)
			continue
		}
		pending = append(pending, w)
	}
	clear(a.transactionWaiters[len(pending):])
	a.transactionWaiters = pending
}
func (a *healthWriteAdmission) grantHealthStartLocked(device string) {
	if a.transactionPermits == nil {
		a.transactionPermits = make(map[string]struct{}, int(a.transactionLimit.Load()))
	}
	a.transactionPermits[device] = struct{}{}
}
func (a *healthWriteAdmission) reserveHealthStart(ctx context.Context, device string) bool {
	if a.transactionLimit.Load() == 0 {
		return true
	}
	a.mu.Lock()
	if ctx.Err() != nil || a.urgent[device] != 0 {
		a.mu.Unlock()
		return false
	}
	a.dispatchHealthStartsLocked()
	if len(a.transactionWaiters) == 0 && len(a.transactionPermits) < int(a.transactionLimit.Load()) {
		a.grantHealthStartLocked(device)
		a.mu.Unlock()
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, transactionStartWait)
	defer cancel()
	w := &healthStartWaiter{device: device, ctx: ctx, ready: make(chan struct{})}
	a.transactionWaiters = append(a.transactionWaiters, w)
	a.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-w.ready:
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if w.granted {
		if ctx.Err() == nil && a.urgent[device] == 0 {
			return true
		}
		delete(a.transactionPermits, device)
	} else {
		for i, v := range a.transactionWaiters {
			if v == w {
				copy(a.transactionWaiters[i:], a.transactionWaiters[i+1:])
				a.transactionWaiters[len(a.transactionWaiters)-1] = nil
				a.transactionWaiters = a.transactionWaiters[:len(a.transactionWaiters)-1]
				break
			}
		}
	}
	a.dispatchHealthStartsLocked()
	return false
}

// resizeHealthStarts only resizes an already enabled gate. In-flight
// transactions retain their permits; growth wakes eligible queued requests.
func (a *healthWriteAdmission) resizeHealthStarts(limit int) bool {
	if limit < 1 || limit > healthWriteConcurrency {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.transactionLimit.Load() == 0 {
		return false
	}
	a.transactionLimit.Store(int32(limit))
	a.dispatchHealthStartsLocked()
	return true
}
