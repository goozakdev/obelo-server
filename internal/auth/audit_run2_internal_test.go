package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/store"
)

func newAuditAuthService(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(db, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if _, err := svc.SetupLocal(context.Background(), "admin", "correct-horse-battery"); err != nil {
		t.Fatalf("setup: %v", err)
	}
	return svc, &now
}

// TestRefusedLoginsRetainNoNewUsernameKeys verifies Finding #1:
// once an IP is throttled, refused logins with distinct long usernames must
// neither retain zero-count entries in loginUserFails nor spend unbounded CPU.
func TestRefusedLoginsRetainNoNewUsernameKeys(t *testing.T) {
	svc, _ := newAuditAuthService(t)
	ip := "203.0.113.50"
	dev := DeviceInput{Name: "d", Platform: "p", ClientID: "c"}

	for i := 0; i < loginIPFailureLimit; i++ {
		_, err := svc.Login(context.Background(), fmt.Sprintf("user-%d", i), "wrong", dev, ip)
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("burn %d: err=%v, want ErrInvalidCredentials", i, err)
		}
	}

	svc.loginUserFails.mu.Lock()
	beforeKeys := len(svc.loginUserFails.counts)
	for k := range svc.loginUserFails.counts {
		if len(k) != 32 {
			t.Errorf("key len = %d, want fixed 32-byte digest", len(k))
		}
	}
	svc.loginUserFails.mu.Unlock()

	if svc.loginUserFails.maxKeys == 0 {
		t.Fatal("loginUserFails.maxKeys must be non-zero")
	}

	bigU := strings.Repeat("\uFDFA", 50_000)
	start := time.Now()
	for i := 0; i < 20; i++ {
		uname := fmt.Sprintf("prefix-%d-%s", i, bigU)
		_, err := svc.Login(context.Background(), uname, "wrong", dev, ip)
		if !errors.Is(err, ErrTooManyLoginAttempts) {
			t.Fatalf("refused attempt %d: err=%v, want ErrTooManyLoginAttempts", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("20 refused oversized logins took %v, expected bounded CPU", elapsed)
	}

	svc.loginUserFails.mu.Lock()
	afterKeys := len(svc.loginUserFails.counts)
	svc.loginUserFails.mu.Unlock()
	if afterKeys != beforeKeys {
		t.Errorf("loginUserFails key count grew from %d to %d after refused logins", beforeKeys, afterKeys)
	}
}

// TestDeviceDescriptorBounds verifies Finding #6 on StartDeviceAuth and Login.
func TestDeviceDescriptorBounds(t *testing.T) {
	svc, _ := newAuditAuthService(t)
	cases := []struct {
		name string
		dev  DeviceInput
	}{
		{"long name", DeviceInput{Name: strings.Repeat("a", 65), Platform: "web", ClientID: "c1"}},
		{"long platform", DeviceInput{Name: "TV", Platform: strings.Repeat("p", 65), ClientID: "c1"}},
		{"long clientId", DeviceInput{Name: "TV", Platform: "web", ClientID: strings.Repeat("c", 129)}},
		{"control char in name", DeviceInput{Name: "TV\x00evil", Platform: "web", ClientID: "c1"}},
		{"control char in clientId", DeviceInput{Name: "TV", Platform: "web", ClientID: "c1\n"}},
		{"invisible char in platform", DeviceInput{Name: "TV", Platform: "web\u200B", ClientID: "c1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.StartDeviceAuth(tc.dev, "203.0.113.1"); !errors.Is(err, ErrInvalidDevice) {
				t.Errorf("StartDeviceAuth(%s) = %v, want ErrInvalidDevice", tc.name, err)
			}
			if _, err := svc.Login(context.Background(), "admin", "correct-horse-battery", tc.dev, "203.0.113.1"); !errors.Is(err, ErrInvalidDevice) {
				t.Errorf("Login(%s) = %v, want ErrInvalidDevice", tc.name, err)
			}
		})
	}
}

// TestConcurrentDeviceAuthStartQuotaAndGlobalCap verifies Finding #7:
// a concurrent burst from one address stays <= maxDeviceAuthStartsPerSource,
// and a burst across many addresses stays <= maxLiveDeviceAuthRequests.
func TestConcurrentDeviceAuthStartQuotaAndGlobalCap(t *testing.T) {
	t.Run("single source burst", func(t *testing.T) {
		svc, _ := newAuditAuthService(t)
		const n = 250
		var okCount, throttledCount, otherCount atomic.Int64
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				_, err := svc.StartDeviceAuth(DeviceInput{
					Name: "TV", Platform: "tvos", ClientID: fmt.Sprintf("tv-%d", idx),
				}, "198.51.100.20")
				switch {
				case err == nil:
					okCount.Add(1)
				case errors.Is(err, ErrDeviceAuthThrottled):
					throttledCount.Add(1)
				default:
					otherCount.Add(1)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		if got := okCount.Load(); got != maxDeviceAuthStartsPerSource {
			t.Errorf("single-source burst succeeded %d times, want %d (throttled=%d other=%d)",
				got, maxDeviceAuthStartsPerSource, throttledCount.Load(), otherCount.Load())
		}
	})

	t.Run("multi source global cap", func(t *testing.T) {
		svc, now := newAuditAuthService(t)
		const sources = 12
		const perSource = 100 // 1200 > 1024 global cap, each source < 128
		var okCount, busyCount, otherCount atomic.Int64
		start := make(chan struct{})
		var wg sync.WaitGroup
		for s := 0; s < sources; s++ {
			ip := fmt.Sprintf("198.51.100.%d", s+1)
			for i := 0; i < perSource; i++ {
				wg.Add(1)
				go func(addr string, idx int) {
					defer wg.Done()
					<-start
					_, err := svc.StartDeviceAuth(DeviceInput{
						Name: "TV", Platform: "tvos", ClientID: fmt.Sprintf("c-%s-%d", addr, idx),
					}, addr)
					switch {
					case err == nil:
						okCount.Add(1)
					case errors.Is(err, ErrDeviceAuthBusy):
						busyCount.Add(1)
					default:
						otherCount.Add(1)
					}
				}(ip, i)
			}
		}
		close(start)
		wg.Wait()

		live, err := svc.store.CountLiveDeviceAuthRequests(formatTime(*now))
		if err != nil {
			t.Fatalf("count live: %v", err)
		}
		if live > maxLiveDeviceAuthRequests {
			t.Errorf("live rows = %d, exceeds maxLiveDeviceAuthRequests=%d", live, maxLiveDeviceAuthRequests)
		}
		if okCount.Load() != maxLiveDeviceAuthRequests {
			t.Errorf("succeeded = %d (busy=%d other=%d), want %d",
				okCount.Load(), busyCount.Load(), otherCount.Load(), maxLiveDeviceAuthRequests)
		}
	})
}
