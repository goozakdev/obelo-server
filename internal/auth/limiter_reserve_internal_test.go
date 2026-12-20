package auth

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/store"
)

// In-package tests for the atomic reserve/refund on fixedWindowLimiter and what
// is built on it: the login and device-approve limits holding under a concurrent
// burst, and the bound on the KDF queue. They read the unexported limits on
// purpose — the claim is "at most `limit` get through", whatever limit is set.

// gatedStore holds each caller at the user lookup (login) or the user-code lookup
// (approve) until the gate opens, so a test can ask how many callers the limiter
// let THROUGH to the expensive step without depending on timing.
type gatedStore struct {
	*store.DB
	gate    chan struct{}
	arrived atomic.Int64
}

func (g *gatedStore) UsersByUsernameKey(key string) ([]store.User, error) {
	g.arrived.Add(1)
	<-g.gate
	return g.DB.UsersByUsernameKey(key)
}

func (g *gatedStore) DeviceAuthByUserCode(code string) (store.DeviceAuthRequest, error) {
	g.arrived.Add(1)
	<-g.gate
	return g.DB.DeviceAuthByUserCode(code)
}

func gatedService(t *testing.T) (*Service, *gatedStore, store.User) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "gated.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	gs := &gatedStore{DB: db, gate: make(chan struct{})}
	svc, err := NewService(gs)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	user, err := svc.SetupLocal(context.Background(), "dummyuser", "dummy-password-1")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return svc, gs, user
}

// holdUntilSettled waits until every goroutine is either refused (returned) or
// held at the gate, then opens the gate for the ones that were admitted.
func holdUntilSettled(t *testing.T, gs *gatedStore, n int, refused *atomic.Int64) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for gs.arrived.Load()+refused.Load() < int64(n) {
		if time.Now().After(deadline) {
			t.Fatalf("callers never settled: arrived=%d refused=%d of %d",
				gs.arrived.Load(), refused.Load(), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(gs.gate)
}

// TestConcurrentWrongPasswordsAreBoundedByTheLimit is the limiter's claim stated
// for a burst: N simultaneous wrong passwords from one address derive at most the
// per-address limit's worth, not N. Check-then-charge-after admitted them all,
// because every request passed the check before the first had been charged.
func TestConcurrentWrongPasswordsAreBoundedByTheLimit(t *testing.T) {
	svc, gs, _ := gatedService(t)
	const n = 3 * loginIPFailureLimit
	dev := DeviceInput{Name: "d", Platform: "p", ClientID: "c"}

	var refused, other atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Login(context.Background(), "dummyuser", "wrong-password", dev, "203.0.113.50")
			switch {
			case errors.Is(err, ErrTooManyLoginAttempts):
				refused.Add(1)
			case !errors.Is(err, ErrInvalidCredentials):
				other.Add(1)
			}
		}()
	}
	holdUntilSettled(t, gs, n, &refused)
	wg.Wait()

	if got := gs.arrived.Load(); got > loginIPFailureLimit {
		t.Errorf("%d concurrent wrong passwords from one address reached the credential check, want at most %d",
			got, loginIPFailureLimit)
	}
	if other.Load() != 0 {
		t.Errorf("%d attempts ended in neither a refusal nor invalid credentials", other.Load())
	}
}

// TestASuccessfulLoginHandsItsReservationBack: the charge made up front is not
// kept for a login that succeeds, or a household that types the right password
// would still meet the limiter.
func TestASuccessfulLoginHandsItsReservationBack(t *testing.T) {
	svc, gs, _ := gatedService(t)
	close(gs.gate)
	dev := DeviceInput{Name: "d", Platform: "p", ClientID: "c"}

	for i := 0; i < 3*loginIPFailureLimit; i++ {
		if _, err := svc.Login(context.Background(), "dummyuser", "dummy-password-1", dev, "203.0.113.51"); err != nil {
			t.Fatalf("login %d with the right password: %v", i, err)
		}
	}
}

// TestConcurrentApproveGuessesAreBoundedByTheLimit is the same claim for the
// device-code approve endpoint.
func TestConcurrentApproveGuessesAreBoundedByTheLimit(t *testing.T) {
	svc, gs, user := gatedService(t)
	const n = 3 * approveFailureLimit

	var refused atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ApproveDeviceCode("ZZZZ", user.ID); errors.Is(err, ErrTooManyAttempts) {
				refused.Add(1)
			}
		}()
	}
	holdUntilSettled(t, gs, n, &refused)
	wg.Wait()

	if got := gs.arrived.Load(); got > approveFailureLimit {
		t.Errorf("%d concurrent wrong codes reached the lookup, want at most %d", got, approveFailureLimit)
	}
}

// TestAReservationRefundsOnlyItsOwnWindow: a refund made after the window it was
// reserved in has run out must not eat into the next window's count.
func TestAReservationRefundsOnlyItsOwnWindow(t *testing.T) {
	l := newFixedWindowLimiter(1, time.Minute)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	first, _ := l.reserve("k", t0)
	if first == nil {
		t.Fatal("first reservation refused")
	}
	if second, _ := l.reserve("k", t0); second != nil {
		t.Fatal("second reservation in the same window admitted at limit 1")
	}
	next, _ := l.reserve("k", t0.Add(2*time.Minute))
	if next == nil {
		t.Fatal("reservation in a fresh window refused")
	}
	first.refund() // belongs to the expired window
	if again, _ := l.reserve("k", t0.Add(2*time.Minute)); again != nil {
		t.Error("a stale refund released a slot in the new window")
	}
	next.refund()
	if again, _ := l.reserve("k", t0.Add(2*time.Minute)); again == nil {
		t.Error("refund of a live reservation did not release it")
	}
}

// fillKDFQueue takes every slot and parks kdfMaxWaiters cancellable waiters behind
// them, so the queue is exactly full. The returned function tears it all down.
func fillKDFQueue(t *testing.T) (teardown func()) {
	t.Helper()
	for i := 0; i < kdfConcurrency; i++ {
		kdfSem <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := int64(0); i < kdfMaxWaiters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = acquireKDF(ctx)
		}()
	}
	deadline := time.Now().Add(10 * time.Second)
	for kdfWaiters.Load() < kdfMaxWaiters {
		if time.Now().After(deadline) {
			t.Fatalf("queue never filled: %d of %d waiting", kdfWaiters.Load(), kdfMaxWaiters)
		}
		time.Sleep(time.Millisecond)
	}
	return func() {
		cancel()
		wg.Wait()
		for i := 0; i < kdfConcurrency; i++ {
			<-kdfSem
		}
	}
}

// TestTheKDFQueueIsBounded: with every slot taken and the queue full, one more
// caller is refused at once instead of joining a line of unbounded length.
func TestTheKDFQueueIsBounded(t *testing.T) {
	teardown := fillKDFQueue(t)
	defer teardown()

	done := make(chan error, 1)
	go func() {
		_, err := acquireKDF(context.Background())
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrKDFBusy) {
			t.Fatalf("acquireKDF past the queue bound = %v, want ErrKDFBusy", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("acquireKDF past the queue bound queued instead of failing fast")
	}
}

// TestALoginRefusedByAFullKDFQueueIsThrottledAndNotCharged: the busy answer is the
// throttled error the handler already maps, and it costs the caller no allowance.
func TestALoginRefusedByAFullKDFQueueIsThrottledAndNotCharged(t *testing.T) {
	svc, gs, _ := gatedService(t)
	close(gs.gate)
	dev := DeviceInput{Name: "d", Platform: "p", ClientID: "c"}

	teardown := fillKDFQueue(t)
	for i := 0; i < 3*loginIPFailureLimit; i++ {
		_, err := svc.Login(context.Background(), "dummyuser", "wrong-password", dev, "203.0.113.52")
		var throttled *LoginThrottledError
		if !errors.As(err, &throttled) {
			teardown()
			t.Fatalf("login %d against a full KDF queue = %v, want *LoginThrottledError", i, err)
		}
	}
	teardown()

	if _, err := svc.Login(context.Background(), "dummyuser", "dummy-password-1", dev, "203.0.113.52"); err != nil {
		t.Errorf("login once the queue drained: %v (refusals must not have been charged)", err)
	}
}
