package api

import (
	"context"
	"testing"
	"time"
)

func TestExecutionBudgetCapsWallClockAndRespectsExpiry(t *testing.T) {
	s := &Server{ctx: context.Background()}
	for _, concurrency := range []int{0, 1, 16} {
		ctx, cancel := s.executionContext(Request{Timeout: 600, Concurrency: concurrency}, time.Now().Add(30*24*time.Hour).Unix())
		deadline, ok := ctx.Deadline()
		cancel()
		rem := time.Until(deadline)
		if !ok || rem > maxExecutionBudget+time.Second || rem < maxExecutionBudget-5*time.Second {
			t.Fatalf("concurrency=%d expected ~15m hard cap, got remaining=%v", concurrency, rem)
		}
	}
	// Small timeout with plenty of TTL stays below the 15m cap.
	ctxShort, cancelShort := s.executionContext(Request{Timeout: 10, Concurrency: 16}, time.Now().Add(time.Hour).Unix())
	shortDeadline, ok := ctxShort.Deadline()
	cancelShort()
	if !ok || time.Until(shortDeadline) >= maxExecutionBudget {
		t.Fatalf("short budget unexpectedly hit 15m cap: %v", time.Until(shortDeadline))
	}
	// Earlier report expiry still clamps the deadline.
	expiry := time.Now().Add(2 * time.Minute).Unix()
	ctx, cancel := s.executionContext(Request{Timeout: 600, Concurrency: 1}, expiry)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if deadline.Unix() != expiry {
		t.Fatal("job must not survive report TTL")
	}
}
