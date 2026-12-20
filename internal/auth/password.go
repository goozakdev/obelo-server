package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

// Password hashing uses argon2id, the modern memory-hard password KDF and the
// current OWASP/PHC recommendation for password storage.
//
// Hashes are stored as a self-describing PHC-style string, so the algorithm and
// its cost parameters can evolve without a schema change: VerifyPassword
// dispatches on the recorded prefix and checks the embedded parameters, so
// raising the cost constants below only affects newly hashed passwords.
//
// All comparisons of derived keys are constant-time.

const (
	argon2idPrefix = "argon2id"
	argon2Version  = 19 // argon2.Version

	// Cost parameters (OWASP 2023 argon2id guidance): 64 MiB memory, 3 passes,
	// 2 lanes. Tune upward as hardware improves; stored hashes carry their own
	// params so raising these does not break existing logins.
	argon2Memory  = 64 * 1024 // KiB
	argon2Time    = 3
	argon2Threads = 2
	argon2KeyLen  = 32 // bytes
	argon2SaltLen = 16 // bytes

	// testArgon2Memory/Time/Threads are the stand-in cost parameters
	// kdfHashParams substitutes inside a test binary (see below). They are
	// the cheapest values argon2.IDKey accepts for a single thread, not a
	// tuned "fast enough" number: a test hashing hundreds of passwords should
	// pay microseconds, not the memory-hard cost that is the whole point of
	// argon2Memory/argon2Time/argon2Threads in production.
	testArgon2Memory  = 8 // KiB
	testArgon2Time    = 1
	testArgon2Threads = 1
)

// ErrPasswordMismatch is returned by VerifyPassword when the password does not
// match the stored hash. It is deliberately indistinguishable from other
// verification failures so callers can return a single generic auth error.
var ErrPasswordMismatch = errors.New("auth: password mismatch")

// HashPassword derives a self-describing PHC-style argon2id hash of the form
//
//	argon2id$v=19$m=65536,t=3,p=2$<base64Salt>$<base64Key>
//
// using a fresh random salt. The full string is what gets persisted; it carries
// every parameter needed to verify later, so the algorithm/cost can evolve
// without a schema change.
//
// It waits for a KDF slot (see the concurrency section at the bottom of this
// file) and cannot be cancelled while it waits. Anything serving a request should
// call HashPasswordContext instead; this form is for startup and for tests, where
// there is no request to hang up.
func HashPassword(password string) (string, error) {
	return HashPasswordContext(context.Background(), password)
}

// HashPasswordContext is HashPassword with a cancellable wait for a KDF slot. If
// ctx is done before a slot frees up it returns ctx.Err() and derives nothing —
// the caller's client has gone, and holding a place in the queue for it would let
// a disconnected caller crowd out a present one.
func HashPasswordContext(ctx context.Context, password string) (string, error) {
	if password == "" {
		return "", errors.New("auth: password must not be empty")
	}
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generating salt: %w", err)
	}

	release, err := acquireKDF(ctx)
	if err != nil {
		return "", err
	}
	defer release()

	memory, time, threads := kdfHashParams()
	key := argon2.IDKey([]byte(password), salt, time, memory, threads, argon2KeyLen)
	return fmt.Sprintf("%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2idPrefix,
		argon2Version,
		memory, time, threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// productionKDFParams returns the argon2id cost parameters a production binary
// derives new hashes with: the OWASP constants above, unconditionally. It is
// the non-test branch kdfParamsFor(false) returns.
func productionKDFParams() (memory uint32, time uint32, threads uint8) {
	return argon2Memory, argon2Time, argon2Threads
}

// kdfParamsFor is the pure selection: cheap stand-in params for isTest, the
// OWASP production params otherwise. It exists separately from kdfHashParams
// so a test can pin kdfParamsFor(false) to the production params directly,
// instead of only ever observing the branch testing.Testing() itself selects.
//
// That pin catches an edit that makes this function ignore isTest and return
// the cheap params unconditionally (e.g. an `if true || isTest`) — the test
// calls kdfParamsFor(false) and gets the wrong answer. It does NOT catch the
// same swap made at either call site: kdfHashParams below hard-coding true
// instead of passing testing.Testing(), or HashPasswordContext calling
// kdfParamsFor(true) or using the cheap constants directly. Every test binary
// already has testing.Testing() == true, so no assertion made *by* a test
// binary can tell those apart from the real wiring.
func kdfParamsFor(isTest bool) (memory uint32, time uint32, threads uint8) {
	if isTest {
		return testArgon2Memory, testArgon2Time, testArgon2Threads
	}
	return productionKDFParams()
}

// kdfHashParams picks the cost parameters HashPasswordContext derives a new
// hash with, keyed on testing.Testing() (Go's own test-or-not signal): inside
// a test binary a suite hashing hundreds of throwaway passwords pays the cheap
// stand-in instead of ~0.2s of memory-hard KDF per call; a production binary
// is never a test binary, so this can never affect what gets stored for a
// real account. VerifyPasswordContext never consults this at all — it reads
// whatever parameters are embedded in the stored PHC string, so a hash
// produced under either branch verifies the same way.
func kdfHashParams() (memory uint32, time uint32, threads uint8) {
	return kdfParamsFor(testing.Testing())
}

// VerifyPassword checks password against a stored hash string. It returns nil on
// a match, ErrPasswordMismatch on a mismatch, and a descriptive error if the
// stored hash is malformed/unsupported. The derived-key comparison is
// constant-time. It dispatches on the stored algorithm prefix.
//
// Like HashPassword it waits uncancellably for a KDF slot; request paths want
// VerifyPasswordContext.
func VerifyPassword(stored, password string) error {
	return VerifyPasswordContext(context.Background(), stored, password)
}

// VerifyPasswordContext is VerifyPassword with a cancellable wait for a KDF slot,
// returning ctx.Err() if the caller goes away before one frees up.
//
// The slot is taken before the algorithm dispatch rather than around the argon2
// call alone. Parsing a PHC string is microseconds, so the bound is unaffected.
func VerifyPasswordContext(ctx context.Context, stored, password string) error {
	release, err := acquireKDF(ctx)
	if err != nil {
		return err
	}
	defer release()

	if !strings.HasPrefix(stored, argon2idPrefix+"$") {
		return fmt.Errorf("auth: unsupported or malformed password hash")
	}
	return verifyArgon2id(stored, password)
}

// verifyArgon2id parses and checks an argon2id PHC string:
//
//	argon2id$v=19$m=65536,t=3,p=2$<b64salt>$<b64key>
func verifyArgon2id(stored, password string) error {
	parts := strings.Split(stored, "$")
	if len(parts) != 5 {
		return fmt.Errorf("auth: malformed argon2id hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[1], "v=%d", &version); err != nil || version != argon2Version {
		return fmt.Errorf("auth: unsupported argon2 version in password hash")
	}
	var mem uint32
	var time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[2], "m=%d,t=%d,p=%d", &mem, &time, &threads); err != nil {
		return fmt.Errorf("auth: invalid argon2 parameters in password hash")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return fmt.Errorf("auth: invalid salt in password hash")
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return fmt.Errorf("auth: invalid key in password hash")
	}
	got := argon2.IDKey([]byte(password), salt, time, mem, threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrPasswordMismatch
	}
	return nil
}

// --- KDF concurrency -------------------------------------------------------

// argon2id is memory-hard on purpose: every derivation allocates argon2Memory
// (64 MiB) and holds it for the whole run. That is what makes an offline cracker
// expensive — and, unmetered, it is also a loaded gun pointed at this process.
// POST /auth/login runs a derivation per request and needs no credentials to do
// it, so with nothing bounding concurrency ~100 simultaneous login POSTs is
// ~6.4 GB of resident memory conjured by an anonymous caller. The box OOMs long
// before the password guessing gets anywhere; the denial of service IS the
// attack, and it is cheaper to mount than the brute force it looks like.
//
// So the KDF is metered. A slot is held ONLY across the derivation, which makes
// peak KDF memory a constant no request volume can move:
//
//	kdfMaxConcurrency × argon2Memory  =  4 × 64 MiB  =  256 MiB
//
// Everything else a login does — the user lookup, the Device upsert, the token
// insert — happens outside the slot. Do not "tidy" this by acquiring once around
// a whole operation: holding a KDF slot across a database write couples the
// memory bound to disk latency, and a bound that depends on how slow the disk is
// today is not a bound.
//
// The meter lives inside HashPassword/VerifyPassword rather than at the call
// sites, deliberately. There are five ways into argon2 from a request — login's
// real verify, login's dummy-hash timing verify, Setup, CreateUser, SetPassword —
// and a sixth added later would silently escape a call-site gate. Here it cannot.
const (
	// kdfMaxConcurrency is the ceiling on the cap below, and the number in the
	// memory arithmetic above. Raising it raises peak RSS by 64 MiB a step; this
	// server is expected to share a box with a media library and possibly a
	// transcode, so 256 MiB of password hashing is already generous.
	kdfMaxConcurrency = 4

	// kdfMinConcurrency keeps a single-CPU host able to log in at all. Zero slots
	// is not a smaller memory bound, it is an outage.
	kdfMinConcurrency = 1
)

// kdfConcurrency is the live cap: one derivation per CPU, clamped to the range
// above. Sizing from GOMAXPROCS rather than pinning a number means a one-core NAS
// does not queue four memory-hungry derivations it cannot run in parallel anyway.
var kdfConcurrency = min(max(runtime.GOMAXPROCS(0), kdfMinConcurrency), kdfMaxConcurrency)

// kdfSem is the counting semaphore, a plain buffered channel rather than
// golang.org/x/sync/semaphore: every acquisition here weighs 1, so the weighted
// semaphore's whole feature is unused, and promoting it from an indirect to a
// direct dependency would be a go.mod change bought for a select statement.
//
// It must exist before dummyHash (service.go), which calls HashPassword during
// package initialization. Go's initialization ordering guarantees that — dummyHash
// depends on HashPassword, which references this variable — but it is the kind of
// guarantee worth writing down, because the failure mode if it were ever violated
// is a send on a nil channel, i.e. a hang at startup with no output.
var kdfSem = make(chan struct{}, kdfConcurrency)

// kdfWaiters counts callers queued on kdfSem right now (not those holding a slot).
var kdfWaiters atomic.Int64

// kdfMaxWaiters bounds that queue. Each waiter is a goroutine and a request, not
// 64 MiB, so the bound is not about memory; it is about latency. A queue without a
// bound lets one source (or several) park thousands of requests ahead of the next
// household member's login, which then waits out the whole line. Past the bound a
// caller is told to come back instead of joining it.
var kdfMaxWaiters = int64(16 * kdfConcurrency)

// ErrKDFBusy is acquireKDF's answer when every slot is taken and the queue behind
// them is full. Nothing was derived. Login turns it into a LoginThrottledError; the hashing paths (Setup, CreateUser, SetPassword)
// hand it up and the API answers it as the same 429.
var ErrKDFBusy = errors.New("auth: too many password checks in progress")

// kdfBusyRetryAfter is what a caller refused with ErrKDFBusy is told to wait: one
// derivation is on the order of a tenth of a second, so a second clears a queue.
const kdfBusyRetryAfter = time.Second

// KDFBusyRetryAfter is kdfBusyRetryAfter for a caller outside the package: the
// Retry-After a handler gives when a hashing path answers ErrKDFBusy.
const KDFBusyRetryAfter = kdfBusyRetryAfter

// acquireKDF takes a derivation slot and returns the function that gives it back.
// It blocks while every slot is busy, up to kdfMaxWaiters callers deep; beyond
// that it returns ErrKDFBusy at once.
//
// Waiting is fine — the login failure limiter (login_limit.go) bounds how much
// work one source can pile up behind this, kdfMaxWaiters bounds how much all of
// them together can — but it must be interruptible: a client that has already
// hung up must not keep a place in line, or a flood of abandoned requests starves
// the one caller still listening.
func acquireKDF(ctx context.Context) (release func(), err error) {
	select {
	case kdfSem <- struct{}{}:
		// Uncontended: don't consult ctx at all. With a free slot AND a done ctx,
		// select picks at random, and a request that could have been served
		// immediately should not lose a coin flip to a context that expired a
		// microsecond ago.
		return func() { <-kdfSem }, nil
	default:
	}
	if kdfWaiters.Add(1) > kdfMaxWaiters {
		kdfWaiters.Add(-1)
		return nil, ErrKDFBusy
	}
	defer kdfWaiters.Add(-1)
	select {
	case kdfSem <- struct{}{}:
		return func() { <-kdfSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
