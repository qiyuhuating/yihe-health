package handlers

import (
	"context"
	"testing"
	"time"
)

func TestHealthTransactionStartFIFOAndSOS(t *testing.T) {
	a := newHealthWriteAdmission()
	a.transactionLimit.Store(1)
	ctx := t.Context()
	for _, device := range []string{"a", "b", "c"} {
		if !a.acquire(ctx, device) {
			t.Fatal("reserve device", device)
		}
	}
	if !a.reserveHealthStart(ctx, "a") {
		t.Fatal("first permit")
	}
	if !a.beginTransaction("a", true) {
		t.Fatal("begin first")
	}
	queue := func(device string, ctx context.Context) <-chan bool {
		t.Helper()
		ch := make(chan bool, 1)
		go func() { ch <- a.reserveHealthStart(ctx, device) }()
		deadline := time.Now().Add(50 * time.Millisecond)
		for {
			a.mu.Lock()
			found := false
			for _, w := range a.transactionWaiters {
				if w.device == device {
					found = true
					break
				}
			}
			a.mu.Unlock()
			if found {
				return ch
			}
			if time.Now().After(deadline) {
				t.Fatal("not queued", device)
			}
			time.Sleep(time.Millisecond)
		}
	}
	b := queue("b", ctx)
	c := queue("c", ctx)
	// The second device is queued before acquiring a connection or row lock.
	// A real local SOS must obtain its reservation without waiting for a.
	release, err := a.prioritizeSOS(ctx, "b", 2)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-b:
		if ok {
			t.Fatal("SOS did not cancel queued start")
		}
	case <-time.After(time.Second):
		t.Fatal("SOS cancellation blocked")
	}
	release()
	select {
	case <-c:
		t.Fatal("permit exceeded")
	default:
	}
	a.finishTransaction("a")
	a.release("a")
	select {
	case ok := <-c:
		if !ok {
			t.Fatal("next FIFO start refused")
		}
	case <-time.After(time.Second):
		t.Fatal("permit not handed off")
	}
	if !a.beginTransaction("c", true) {
		t.Fatal("begin third")
	}
	a.release("b")
	a.finishTransaction("c")
	a.release("c")
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.transactionPermits) != 0 || len(a.transactionWaiters) != 0 || len(a.active) != 0 {
		t.Fatal("leaked admission state")
	}
}

func TestHealthTransactionStartCancellation(t *testing.T) {
	a := newHealthWriteAdmission()
	a.transactionLimit.Store(1)
	ctx := t.Context()
	if !a.acquire(ctx, "a") || !a.acquire(ctx, "b") || !a.reserveHealthStart(ctx, "a") {
		t.Fatal("setup")
	}
	c, cancel := context.WithCancel(ctx)
	done := make(chan bool, 1)
	go func() { done <- a.reserveHealthStart(c, "b") }()
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("canceled start granted")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled start blocked")
	}
	a.release("b")
	a.release("a")
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.transactionPermits) != 0 || len(a.transactionWaiters) != 0 {
		t.Fatal("leaked start state")
	}
}

// Shrink cannot revoke a running transaction, and growth must wake the queue
// without changing the ordinary upload reservation or SOS priority budget.
func TestHealthTransactionStartResize(t *testing.T) {
	a := newHealthWriteAdmission()
	if a.resizeHealthStarts(2) {
		t.Fatal("enabled disabled gate")
	}
	a.transactionLimit.Store(2)
	ctx := t.Context()
	for _, device := range []string{"a", "b", "c", "d"} {
		if !a.acquire(ctx, device) {
			t.Fatal("reserve", device)
		}
	}
	for _, device := range []string{"a", "b"} {
		if !a.reserveHealthStart(ctx, device) || !a.beginTransaction(device, true) {
			t.Fatal("start", device)
		}
	}
	c := &healthStartWaiter{device: "c", ctx: ctx, ready: make(chan struct{})}
	d := &healthStartWaiter{device: "d", ctx: ctx, ready: make(chan struct{})}
	a.mu.Lock()
	a.transactionWaiters = append(a.transactionWaiters, c, d)
	a.mu.Unlock()
	if !a.resizeHealthStarts(1) {
		t.Fatal("shrink")
	}
	a.mu.Lock()
	if len(a.transactionPermits) != 2 || c.granted || d.granted {
		t.Fatal("shrink revoked or exceeded permits")
	}
	a.mu.Unlock()
	a.finishTransaction("a")
	if c.granted {
		t.Fatal("grant above reduced budget")
	}
	a.finishTransaction("b")
	if !c.granted || d.granted {
		t.Fatal("FIFO after shrink")
	}
	if !a.resizeHealthStarts(2) || !d.granted {
		t.Fatal("growth did not wake queue")
	}
	if a.resizeHealthStarts(0) || a.resizeHealthStarts(healthWriteConcurrency+1) {
		t.Fatal("invalid resize")
	}
	if a.limit != healthWriteConcurrency || a.urgentLimit != healthWriteUrgentConcurrency {
		t.Fatal("unrelated admission limit changed")
	}
	for _, device := range []string{"a", "b", "c", "d"} {
		a.release(device)
	}
	if len(a.transactionPermits) != 0 || len(a.transactionWaiters) != 0 {
		t.Fatal("leaked permits")
	}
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
