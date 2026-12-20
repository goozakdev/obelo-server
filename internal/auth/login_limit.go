package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/goozakdev/obelo-server/internal/store"
)

// The brute-force limit on password login.
//
// POST /auth/login is the one unauthenticated endpoint that will verify a
// password for anybody who asks, which makes it two things at once: a guessing
// oracle, and — because every verify allocates 64 MiB of argon2 (password.go) — a
// memory amplifier. The KDF semaphore bounds the memory. This bounds the
// guessing, and by bounding the guessing it also bounds how deep the KDF queue
// can ever get, which is what makes waiting for a slot an acceptable thing to do.
//
// Two counters, checked independently, and an attempt is refused if EITHER is
// over its limit:
//
//   - by username, because an IP-only counter lets a botnet spread one password
//     list across a thousand hosts and never trip anything;
//   - by client IP, because a username-only counter lets one host walk the entire
//     user list, a guess per name, forever.
//
// Neither alone is a control. Together they are.

const (
	// loginFailureWindow is how long a tripped counter stays tripped. Long enough
	// that a refused attacker's effective guess rate collapses (15 guesses per
	// quarter hour is not a password search), short enough that a human who
	// genuinely fumbled their password waits out an annoyance rather than filing a
	// support ticket with themselves.
	loginFailureWindow = 15 * time.Minute

	// loginIPFailureLimit is the per-source-address allowance, and the tighter of
	// the two on purpose — see loginUserFailureLimit for why the ordering matters.
	// Fifteen wrong passwords in a quarter hour from ONE device is already well
	// past "the remote's keyboard is awful"; a household's devices each have their
	// own LAN address, so one member fumbling does not spend anybody else's budget.
	//
	// Behind a reverse proxy this degrades UNLESS THE OPERATOR NAMES THE PROXY.
	// The client address comes from clientIP in the api package, which reads
	// X-Forwarded-For only from a peer inside OBELO_TRUSTED_PROXIES (ADR-0041) —
	// with that set, each client behind the proxy carries its own budget, as on the
	// LAN. With it unset, every request appears to come from the proxy and this
	// becomes a single global counter: stricter than intended rather than looser,
	// which is the safe direction to fail, and the reason the header is not read
	// until somebody vouches for the upstream that writes it.
	//
	// The number was derived against that degraded case and is left where it is. It
	// holds up in both: 15 is a per-device allowance either way, and a configured
	// proxy only makes it discriminate better.
	loginIPFailureLimit = 15

	// loginUserFailureLimit is the per-username allowance, and it is deliberately
	// the LOOSER of the two, because this is the counter an attacker can turn
	// around and point at a real person: nothing stops them from spending 30 wrong
	// guesses on "brandon" purely to lock brandon out for the next quarter hour.
	//
	// That tradeoff is accepted. This is a household server with a handful of
	// Users, and the alternative — no username counter at all — hands a distributed
	// attacker unlimited guesses against one account, which is worse than a
	// nuisance. Two things keep it a nuisance rather than an outage: the per-IP
	// limit is LOWER, so a single-host attacker locks themselves out at 15 and
	// never reaches 30 (deliberately locking someone out costs two source
	// addresses, spending 15 failures each), and the window is minutes — there is
	// no admin unlock to wait on and no state anyone has to clear. If this number
	// ever needs changing, raise it. Lowering it makes the lockout cheaper to mount.
	loginUserFailureLimit = 30

	// loginUserMaxKeys caps the number of distinct username buckets held at once.
	// Together with refund deleting zero-count entries and fixed-size digest keys,
	// this bounds per-username limiter memory independently of attacker input.
	loginUserMaxKeys = 4096

	// maxLoginUsernameBytes caps the raw submitted username length before any
	// Unicode normalization runs. Valid usernames are at most 64 code points;
	// over-long inputs cannot match any local account and must not spend
	// unbounded CPU in NFD/NFKD normalization.
	maxLoginUsernameBytes = 1024
)

// ErrTooManyLoginAttempts is returned by Login when either failure counter is
// over its limit. The api layer maps it to 429 with the TOO_MANY_ATTEMPTS
// envelope code and a Retry-After header.
//
// It is returned BEFORE any credential check and is identical for a known and an
// unknown username. That is load-bearing: an attacker who could tell the two
// refusals apart would hold a username oracle that costs no password guesses at
// all — the cheapest possible version of what they came for. It is also why the
// refusal cannot be made friendlier ("no such user, so nothing to lock") without
// giving the whole thing away.
var ErrTooManyLoginAttempts = errors.New("auth: too many failed login attempts")

// LoginThrottledError is what Login actually returns when it refuses. It carries
// what is left of the window so the api layer can answer with Retry-After; a
// caller that does not care matches errors.Is(err, ErrTooManyLoginAttempts) and
// never has to know this type exists.
type LoginThrottledError struct {
	// RetryAfter is the time remaining on the tripped window. When both counters
	// are over, it is the longer of the two, so a client that honors it comes back
	// once rather than being refused a second time for the other counter.
	RetryAfter time.Duration
}

func (e *LoginThrottledError) Error() string { return ErrTooManyLoginAttempts.Error() }

// Unwrap makes errors.Is(err, ErrTooManyLoginAttempts) true, so handlers switch
// on the sentinel like every other auth error and the carried duration is purely
// additive.
func (e *LoginThrottledError) Unwrap() error { return ErrTooManyLoginAttempts }

// refuseLogin reports whether this attempt must be turned away before any
// credential work happens, returning the error to hand back if so. When it admits
// the attempt it has already CHARGED it, atomically with the check (reserve), and
// returns the reservation: the caller keeps the charge only if the attempt ends as
// a failed guess, and refunds it otherwise — a success, a caller who hung up
// (kdfAbandoned), a store error. Check-then-charge-later let every request in
// flight before the first failure landed pass the check, so the limits bounded
// only sequential guessing.
//
// The username is counted by loginUserKey, the key the user lookup matches on,
// so varying the case, width or surrounding whitespace of a name buys no fresh
// bucket: every way of typing one User is that User's one counter. An empty
// clientIP means the api layer could not parse a host out of RemoteAddr; every
// such request shares one bucket, which is stricter than keying them apart and
// never looser.
//
// Both counters are consulted unconditionally, even when the first already says
// no. Short-circuiting would make the refusal's cost depend on which counter
// tripped, and a timing difference is exactly the kind of side channel this
// refusal is otherwise careful not to have.
func (s *Service) refuseLogin(username, clientIP string) (loginReservation, error) {
	now := s.now()
	user, userRetry := s.loginUserFails.reserve(loginUserKey(username), now)
	ip, ipRetry := s.loginIPFails.reserve(sourceKey(clientIP), now)
	if user != nil && ip != nil {
		return loginReservation{user: user, ip: ip}, nil
	}
	// Refused on either counter: hand back the one that did admit, so a refusal
	// charges nobody.
	user.refund()
	ip.refund()
	return loginReservation{}, &LoginThrottledError{RetryAfter: max(userRetry, ipRetry)}
}

// loginReservation is the pair of events refuseLogin reserved for one attempt.
// They are charged up front, before the derivation, so concurrent attempts cannot
// all pass the check ahead of the first charge; Login refunds them unless the
// attempt turns out to be a failed guess.
type loginReservation struct {
	user, ip *reservation
}

func (r loginReservation) refund() {
	r.user.refund()
	r.ip.refund()
}

// kdfAbandoned reports whether err is the KDF meter (password.go) saying the
// caller went away before their derivation ever started — acquireKDF is the only
// thing on these paths that returns a bare context error, since the verifiers
// themselves answer with ErrPasswordMismatch or a parse complaint.
//
// Such an attempt is NOT charged as a failure: no password was ever checked, so
// there is nothing to count. Nor is that a way to guess for free — a caller who
// hangs up before the derivation runs never learns whether the password was
// right, which is the entire thing the counter is protecting.
func kdfAbandoned(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// loginUserKey is what the per-username counter keys on: a fixed-size SHA-256
// digest of the normalized username (localUsername, then store.UsernameKey).
// Inputs longer than maxLoginUsernameBytes are collapsed into a single shared
// over-long bucket before normalization so an attacker cannot spend unbounded
// CPU or retain attacker-sized map keys.
func loginUserKey(username string) string {
	if len(username) > maxLoginUsernameBytes {
		sum := sha256.Sum256([]byte("\x00overlong-login-username"))
		return string(sum[:])
	}
	sum := sha256.Sum256([]byte(store.UsernameKey(localUsername(username))))
	return string(sum[:])
}
