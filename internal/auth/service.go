// Package auth is the authentication spine (ADR-0013, ADR-0015): first-Admin
// bootstrap via a one-time claim token, password verification, opaque
// DB-backed bearer tokens, and Device lifecycle.
//
// It is deliberately transport-agnostic — it speaks Users, Devices, and tokens,
// not HTTP. The api package wraps it in thin handlers and a bearer-auth
// middleware (ADR-0006 modular-monolith seam). All secrets live here: tokens
// are generated and hashed in this package, passwords are hashed and verified
// here, and nothing in a returned value or error leaks a raw token or
// plaintext password.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/goozakdev/obelo-server/internal/store"
	"golang.org/x/text/unicode/norm"
)

// Role values a User may hold (CONTEXT.md: Admin manages; Member browses/plays;
// Remote is a linked Server, not a person).
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
	// RoleRemote is the role a LINKED SERVER holds on this one (ADR-0054). It is a
	// User so that grants, the Rating ceiling, access.Service.Resolve, the
	// Device/token binding and the 404 posture apply to it with no new enforcement
	// code — and it is its own ROLE rather than a flag on a Member so that every
	// guard reads as one field test.
	//
	// What it does NOT have, all enforced here or in the schema: a password (its
	// only credential is the token an Invite leaves behind,
	// ADR-0055), a way to log in, a place in the roster, watch state, or any route
	// to another role.
	RoleRemote = "remote"
)

// Store is the persistence the auth service needs. *store.DB satisfies it; the
// interface keeps the seam explicit and the service unit-testable.
type Store interface {
	CountUsers() (int, error)
	CreateAdmin(id, username, passwordHash string) (store.User, error)
	CreateUser(id, username, role, passwordHash string) (store.User, error)
	ListUsers() ([]store.User, error)
	UserByID(id string) (store.User, error)
	UserByUsername(username string) (store.User, error)
	UsersByUsernameKey(key string) ([]store.User, error)
	CountAdmins() (int, error)
	SetUserPassword(id, passwordHash string) error
	DeleteUser(id string) error
	UpsertDevice(newID, userID, clientID, name, platform string) (store.Device, error)
	DevicesByUser(userID string) ([]store.Device, error)
	LastDeviceSeenByUser() (map[string]string, error)
	DeviceByID(id string) (store.Device, error)
	DeleteDevice(id string) error
	InsertToken(tokenHash, deviceID, userID string) error
	LookupToken(tokenHash string) (store.TokenIdentity, error)
	DeleteToken(tokenHash string) error
	// Device authorization grant (ADR-0036).
	InsertDeviceAuthRequest(req store.DeviceAuthRequest) error
	DeviceAuthByUserCode(userCode string) (store.DeviceAuthRequest, error)
	DeviceAuthByCodeHash(hash string) (store.DeviceAuthRequest, error)
	ApproveDeviceAuth(userCode, userID, now string) error
	RedeemDeviceAuth(hash, now string) (store.DeviceAuthRequest, error)
	TouchDeviceAuthPoll(hash, now string) (string, error)
	CountLiveDeviceAuthRequests(now string) (int, error)
	DeleteExpiredDeviceAuthRequests(now string) error
	// Link invites (ADR-0055 §1) — the `remote` role's one-time credential. A
	// THIRD namespace, separate from both the bearer tokens above and the stream
	// tokens below: an invite code can never authenticate as either, and neither
	// can be redeemed as an invite.
	InsertLinkInvite(inv store.LinkInvite) error
	LinkInviteByCodeHash(hash string) (store.LinkInvite, error)
	RedeemLinkInvite(hash, now string) (store.LinkInvite, error)
	DeleteUnredeemedLinkInvites(userID string) error
	DeleteExpiredLinkInvites(now string) error
	// Session stream tokens (.scratch/session-stream-tokens). A SEPARATE namespace
	// from InsertToken/LookupToken above, and deliberately so: nothing here reads
	// or writes auth_tokens, so a stream token can never authenticate as a bearer
	// and a bearer can never authenticate as a stream token.
	InsertStreamToken(t store.StreamToken) error
	LiveStreamToken(hash, now string) (store.StreamToken, error)
	LiveStreamTokenForSession(hash, sessionID, now string) (store.StreamToken, error)
	DeleteStreamTokensForSession(sessionID string) error
	DeleteExpiredStreamTokens(now string) error
	// External identities (ADR-0063): keyed by (plugin id, subject), each held by
	// exactly one User. See sign_in.go.
	ExternalIdentityUser(pluginID, subject string) (store.User, error)
	RecordExternalSignIn(pluginID, subject, username string, groups []string) error
	CreateExternalMember(id, username, pluginID, subject, providerUsername string, groups []string) (store.User, error)
	AttachExternalIdentity(userID, pluginID, subject, providerUsername string, groups []string) error
	ExternalIdentitiesByUser(userID string) ([]store.ExternalIdentity, error)
	SetExternalRefreshToken(pluginID, subject, token string) error
	// Group mapping (ADR-0063 decisions 4 and 5). See group_mapping.go.
	GroupMapping(pluginID string) ([]store.GroupMappingRule, error)
	ApplyMappedAccess(userID, role string, libraryIDs []string) (bool, error)
	CountLocalPasswordAdmins() (int, error)
	DeleteUserKeepingAnAdmin(userID string) error
	DeleteSessionsForUser(userID string) error
	SetPasswordEndingOtherSessions(userID, passwordHash, keepTokenHash string, keepStreamSessions []string) error
}

// Common service errors, mapped to HTTP envelopes by the api layer. They are
// intentionally coarse so that login failures cannot be probed apart (an
// unknown username and a wrong password both surface as ErrInvalidCredentials).
var (
	ErrSetupClosed        = errors.New("auth: setup already completed")
	ErrInvalidClaimToken  = errors.New("auth: invalid claim token")
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrInvalidToken       = errors.New("auth: invalid or revoked token")
	ErrDeviceNotFound     = errors.New("auth: device not found")
	ErrForbidden          = errors.New("auth: not permitted")
	// User-management errors (Admin-scope /users surface).
	ErrUserNotFound  = errors.New("auth: user not found")
	ErrUsernameTaken = errors.New("auth: username already taken")
	ErrLastAdmin     = errors.New("auth: cannot remove the last admin")
	ErrInvalidUser   = errors.New("auth: invalid user input")
	// ErrCredentialsRequired: setup was given an empty username or password.
	ErrCredentialsRequired = errors.New("auth: username and password are required")
	// ErrDeviceClientIDRequired: a sign-in or device-authorization start named no
	// device.clientId.
	ErrDeviceClientIDRequired = errors.New("auth: device.clientId is required")
	// ErrInvalidDevice: a client-supplied device descriptor exceeded length bounds
	// or contained control/invisible characters.
	ErrInvalidDevice = errors.New("auth: invalid device descriptor")
	// ErrRoleChange: a role change would cross the `remote` boundary (ADR-0054) —
	// promoting a linked Server to a person, or demoting a person to one. A remote
	// User is created remote and dies remote (→ 422 ROLE_CHANGE).
	ErrRoleChange = errors.New("auth: cannot change a role to or from remote")
)

// ErrLastLocalPasswordAdmin: the change would leave no Admin holding a Local
// password (ADR-0063 decision 5). It is an ErrLastAdmin, so every caller that
// already refuses that one refuses this one the same way.
var ErrLastLocalPasswordAdmin = fmt.Errorf("%w holding a local password", ErrLastAdmin)

// Service implements the authentication operations. It holds the one-time claim
// token in memory (see NewService) — there is no on-disk claim-token state.
type Service struct {
	store Store

	// onAccessChange, when set, is told the id of a User whose role or granted
	// Libraries a Group mapping just moved (SetOnAccessChange).
	onAccessChange func(userID string)

	// claimToken is the one-time bootstrap secret (ADR-0013). It is held only in
	// memory: regenerated fresh on each boot while zero Users exist, and cleared
	// once the first Admin is created. Because it is never persisted, a restart
	// before setup rotates it (the operator reads the new value from the logs),
	// and after setup the zero-users state is unreachable without wiping the data
	// dir — so the token can never be reused.
	mu         sync.RWMutex
	claimToken string

	// now is the clock. It exists as a field only so tests can move time: the
	// Device authorization grant (ADR-0036) turns on expiry windows and a rate
	// limiter, and a test that had to sleep for five real minutes to watch a code
	// expire would never be written, which means the expiry would never be tested.
	now func() time.Time

	// The per-boot abuse counters. All four are the same fixedWindowLimiter
	// (fixed_window_limiter.go); what differs is what they are keyed by, how
	// generous they are, and — this is the one that is easy to misread — WHAT THEY
	// COUNT.
	//
	//   approveFails      — device-code approve FAILURES, keyed by User (that
	//                       endpoint is authenticated, so there is always one).
	//   loginUserFails    — password login failures, keyed by submitted username.
	//   loginIPFails      — password login failures, keyed by client IP.
	//   deviceStartQuota  — device-code starts that SUCCEEDED, keyed by client IP.
	//   linkRedeemFails   — link-invite redemption FAILURES, keyed by client IP
	//                       (that endpoint is unauthenticated by necessity, so
	//                       there is no User to key on — see link_invite.go).
	//   redirectStarts    — redirect sign-in STARTS, keyed by client IP (an IPv6
	//                       one by its /64), holding a bounded number of sources;
	//                       see redirect_start_limit.go.
	//
	// The first three are free until somebody is wrong repeatedly. The fourth is a
	// quota on a scarce resource rather than a penalty for being wrong, because a
	// successful start is exactly what consumes a slot in the live code space; see
	// maxDeviceAuthStartsPerSource in device_auth.go for why that difference forces
	// a different number.
	//
	// Login checks BOTH of its counters and refuses if either is over; see
	// login_limit.go for why one without the other is not a control.
	approveFails     *fixedWindowLimiter
	loginUserFails   *fixedWindowLimiter
	loginIPFails     *fixedWindowLimiter
	deviceStartQuota *fixedWindowLimiter
	linkRedeemFails  *fixedWindowLimiter
	redirectStarts   *fixedWindowLimiter

	// deviceStartMu serializes the sweep + live-count + insert in StartDeviceAuth
	// so concurrent bursts cannot slip past maxLiveDeviceAuthRequests.
	deviceStartMu sync.Mutex

	// signIn is the ordered password-flow Sign-in providers a login asks after
	// the Local password (ADR-0063). Empty unless UseSignInProviders was called.
	signIn signIn

	// reauth is the live re-auth grants an attach can present (reauth.go).
	reauth reauthGrants
}

// Option configures the Service. Present for the clock seam; NewService's
// zero-option form is the production path.
type Option func(*Service)

// WithClock replaces the service's clock. Tests use it to expire codes and open
// rate-limit windows without sleeping.
func WithClock(now func() time.Time) Option {
	return func(s *Service) { s.now = now }
}

// NewService builds the auth service. If the database has zero Users it
// generates a fresh one-time claim token (returned via ClaimToken for the
// bootstrap to log); otherwise the claim token is empty and setup is closed.
func NewService(s Store, opts ...Option) (*Service, error) {
	loginUserLimiter := newFixedWindowLimiter(loginUserFailureLimit, loginFailureWindow)
	loginUserLimiter.maxKeys = loginUserMaxKeys
	svc := &Service{
		store:            s,
		now:              time.Now,
		approveFails:     newFixedWindowLimiter(approveFailureLimit, approveFailureWindow),
		loginUserFails:   loginUserLimiter,
		loginIPFails:     newFixedWindowLimiter(loginIPFailureLimit, loginFailureWindow),
		deviceStartQuota: newFixedWindowLimiter(maxDeviceAuthStartsPerSource, deviceAuthStartWindow),
		linkRedeemFails:  newFixedWindowLimiter(linkRedeemFailureLimit, linkRedeemFailureWindow),
		redirectStarts:   newRedirectStartLimiter(),
	}
	for _, opt := range opts {
		opt(svc)
	}
	n, err := s.CountUsers()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		tok, err := generateClaimToken()
		if err != nil {
			return nil, err
		}
		svc.claimToken = tok
	}
	return svc, nil
}

// generateClaimToken returns a high-entropy, human-typable claim token.
func generateClaimToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: generating claim token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ClaimToken returns the current one-time claim token, or "" if setup is closed
// (an Admin already exists). The caller (bootstrap) logs it; it is never
// returned over the API.
func (s *Service) ClaimToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.claimToken
}

// SetupRequired reports whether the first Admin still needs bootstrapping.
func (s *Service) SetupRequired() (bool, error) {
	n, err := s.store.CountUsers()
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

// Setup creates the first Admin, given the correct claim token. It is refused
// once any User exists (ErrSetupClosed) or if the token is wrong/absent
// (ErrInvalidClaimToken). On success the in-memory claim token is cleared so it
// cannot be reused. The comparison is constant-time.
//
// ctx is threaded in for the KDF meter (password.go), and only reaches it after
// the claim token has already been checked — a caller with the wrong token never
// gets as far as costing us a derivation.
func (s *Service) Setup(ctx context.Context, claimToken, username, password string) (store.User, error) {
	return s.setup(ctx, claimToken, true, username, password)
}

// SetupLocal is Setup for a request from the local network (ADR-0072): the claim
// token is neither required nor read. Everything else — closed once any User
// exists, credential checks, the race guard — is identical.
func (s *Service) SetupLocal(ctx context.Context, username, password string) (store.User, error) {
	return s.setup(ctx, "", false, username, password)
}

func (s *Service) setup(ctx context.Context, claimToken string, tokenRequired bool, username, password string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Re-check user count under the lock so two concurrent setups can't both win.
	n, err := s.store.CountUsers()
	if err != nil {
		return store.User{}, err
	}
	if n > 0 || s.claimToken == "" {
		return store.User{}, ErrSetupClosed
	}
	if tokenRequired && (claimToken == "" || subtle.ConstantTimeCompare([]byte(claimToken), []byte(s.claimToken)) != 1) {
		return store.User{}, ErrInvalidClaimToken
	}
	username = localUsername(username)
	if username == "" || password == "" {
		return store.User{}, ErrCredentialsRequired
	}
	username, ok := normalizeUsername(username)
	if !ok {
		return store.User{}, ErrInvalidUser
	}

	hash, err := HashPasswordContext(ctx, password)
	if err != nil {
		return store.User{}, err
	}
	user, err := s.store.CreateAdmin(uuid.NewString(), username, hash)
	if errors.Is(err, store.ErrUsernameHeld) || isUniqueViolation(err) {
		// Only a racing insert, since there were no Users a moment ago.
		return store.User{}, ErrUsernameTaken
	}
	if err != nil {
		return store.User{}, err
	}

	// First Admin exists now; close setup permanently for this process.
	s.claimToken = ""
	return user, nil
}

// LoginResult bundles what a successful login returns: the raw bearer token
// (shown once), the User, and the resolved Device.
type LoginResult struct {
	Token  string
	User   store.User
	Device store.Device
}

// DeviceInput is the client-supplied Device descriptor on login.
type DeviceInput struct {
	Name     string
	Platform string
	ClientID string
}

// Login verifies credentials, reuses/refreshes the Device for the stable
// clientId (no duplicates), mints a fresh opaque token, stores only its hash,
// and returns the raw token to the caller. A bad username or password both
// yield ErrInvalidCredentials.
//
// clientIP is the caller's source address, and the auth package takes it as a
// plain string precisely so it can stay transport-agnostic — deriving it is the
// api layer's job (see clientIP there: RemoteAddr, and X-Forwarded-For only from
// a peer the operator listed in OBELO_TRUSTED_PROXIES). Pass "" if there
// genuinely is none; those callers then share one bucket in the per-IP counter,
// which is stricter, not looser.
//
// Too many recent FAILURES from this username or this address yield
// ErrTooManyLoginAttempts, returned before any credential work — see
// login_limit.go. A successful login charges nothing, so a household that types
// its passwords correctly never meets the limiter at all.
func (s *Service) Login(ctx context.Context, username, password string, dev DeviceInput, clientIP string) (LoginResult, error) {
	if err := ValidateDevice(dev); err != nil {
		return LoginResult{}, err
	}

	// Before the user lookup, before the KDF, before anything that could differ
	// between a real username and a made-up one. This ordering is the whole reason
	// the refusal leaks nothing.
	//
	// The username is found, and counted, as uniqueness compares it (username.go):
	// "ADA" typed is the User "Ada", and one name to the limiter.
	typed := username
	overlong := len(username) > maxLoginUsernameBytes
	if !overlong {
		username = localUsername(username)
	}
	reserved, err := s.refuseLogin(username, clientIP)
	if err != nil {
		return LoginResult{}, err
	}
	// The attempt is already charged. Only a failed guess keeps the charge; every
	// other way out hands it back.
	keepCharge := false
	defer func() {
		if !keepCharge {
			reserved.refund()
		}
	}()

	var user store.User
	if overlong {
		err = store.ErrNotFound
	} else {
		user, err = s.userSigningInAs(username)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		// A store failure is our fault, not the caller's; charging it would let a
		// sick database lock out the people trying to use it.
		return LoginResult{}, err
	}
	// The Local password is tried first, and ALWAYS costs one verification. When
	// there is no Local password to try — no such username; a `remote` User, which
	// has none and may never log in with one (ADR-0054); a Member minted from an
	// External identity, which has none either (ADR-0063) — the verification runs
	// against dummyHash instead, and fails.
	//
	// Every one of those goes through VerifyPasswordContext like the real one, so it
	// queues on the same KDF semaphore: a dummy verify that skipped the queue would
	// return instantly under load while a real one waited, which is the timing
	// difference this call exists to erase, reintroduced by the fix for a different
	// problem. The `remote` refusal in particular must not become an early return,
	// which is the shape that guard reads like it wants: an early return would
	// answer instantly while every real login queued on the KDF semaphore, making
	// the role of any name an attacker can guess readable off the clock; the
	// unknown-username case is the record of that exact bug being fixed once
	// already. On every refusal the ONLY thing a caller learns is "those credentials
	// are not good", which is all any of them says.
	local := err == nil && user.Role != RoleRemote && user.PasswordHash != ""
	hash := dummyHash
	if local {
		hash = user.PasswordHash
	}
	verr := VerifyPasswordContext(ctx, hash, password)
	if kdfAbandoned(verr) {
		return LoginResult{}, verr
	}
	if errors.Is(verr, ErrKDFBusy) {
		// Too many derivations already queued; nothing was checked, so nothing is
		// charged. Answered as throttled, the error the caller already handles.
		return LoginResult{}, &LoginThrottledError{RetryAfter: kdfBusyRetryAfter}
	}
	if local && verr == nil {
		// Everything past "the password was right" is shared with the device-code
		// grant (ADR-0036), which authenticates differently but must produce an
		// identical session. issueSession is that shared tail; see device_auth.go.
		return s.issueSession(user, dev)
	}

	// Then each enabled password-flow Sign-in provider, in the Admin's order; the
	// first to accept wins (ADR-0063 decision 6). This runs on EVERY path the Local
	// password did not sign in — wrong password, unknown username, no Local
	// password — so a refusal costs the same work whichever refusal it is, and an
	// accepted answer resolves by External identity, never by the username typed
	// here. See sign_in.go.
	res, err := s.signInExternally(ctx, typed, password, dev)
	if errors.Is(err, errNoProviderAccepted) {
		keepCharge = true
		return LoginResult{}, ErrInvalidCredentials
	}
	return res, err
}

// userSigningInAs is the User a sign-in typed as username means: the one whose
// username has its UsernameKey. Users stored before usernames were unique
// regardless of case can share a key; then only the one stored exactly as typed
// (in NFC, or as it was typed) is meant, and with none of them it is nobody.
func (s *Service) userSigningInAs(username string) (store.User, error) {
	users, err := s.store.UsersByUsernameKey(store.UsernameKey(username))
	if err != nil {
		return store.User{}, err
	}
	if len(users) == 1 {
		return users[0], nil
	}
	for _, exact := range []string{norm.NFC.String(username), username} {
		for _, u := range users {
			if u.Username == exact {
				return u, nil
			}
		}
	}
	return store.User{}, store.ErrNotFound
}

// dummyHashFallback is the hash of a discarded random value — 32 bytes from
// crypto/rand, hashed once outside this repo and thrown away with no record
// of the plaintext — encoded at the package's current argon2id parameters. It
// is used only if dummyHash's initializer below ever fails at package
// initialization, in its crypto/rand read or its HashPassword call (it does
// not, in practice); TestDummyHashFallbackParamsMatchCurrent
// pins its parameters to argon2Memory/argon2Time/argon2Threads so a future
// cost bump cannot silently leave it hashed at stale, cheaper cost.
const dummyHashFallback = "argon2id$v=19$m=65536,t=3,p=2$ZfsTl0/ez/6MQD+vNKpQdw$RFjX+UhvWtmUDshzco0je5ZEFpv2JAYj26H9Gnsq22Q"

// dummyHash is a well-formed argon2id hash, used to equalize login timing when
// the username is unknown so attackers can't distinguish "no such user" from
// "wrong password" by response time. It is the hash of 32 bytes read from
// crypto/rand and discarded immediately, so no plaintext anyone can read out
// of the source — or guess — ever verifies against it.
//
// It is derived once, at package initialization, via the uncancellable
// HashPassword — there is no request to hang up on here, and the KDF semaphore it
// takes is uncontended because nothing is serving yet. Do not make this lazy: a
// first-use derivation would make the very first unknown-username login slower
// than every one after it, which is a timing difference in the function whose job
// is not having one.
var dummyHash = func() string {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		// Falling back to dummyHashFallback (current cost parameters) keeps
		// VerifyPassword on the same code path with the same work; no plaintext
		// that produced it is known, so it never matches a real login attempt.
		return dummyHashFallback
	}
	h, err := HashPassword(base64.RawStdEncoding.EncodeToString(random))
	if err != nil {
		return dummyHashFallback
	}
	return h
}()

// Authenticate resolves a raw bearer token to its identity, or ErrInvalidToken
// if the token is unknown/revoked. The middleware calls this per request.
func (s *Service) Authenticate(rawToken string) (store.TokenIdentity, error) {
	if rawToken == "" {
		return store.TokenIdentity{}, ErrInvalidToken
	}
	id, err := s.store.LookupToken(hashToken(rawToken))
	if errors.Is(err, store.ErrNotFound) {
		return store.TokenIdentity{}, ErrInvalidToken
	}
	if err != nil {
		return store.TokenIdentity{}, err
	}
	return id, nil
}

// Logout revokes the current token by deleting it. Idempotent.
func (s *Service) Logout(rawToken string) error {
	return s.store.DeleteToken(hashToken(rawToken))
}

// Devices lists the given User's Devices.
func (s *Service) Devices(userID string) ([]store.Device, error) {
	return s.store.DevicesByUser(userID)
}

// DeleteDevice removes a Device (and cascades to its tokens, revoking access
// immediately). The caller must be the Device's owner or an Admin; otherwise
// ErrForbidden. A missing Device yields ErrDeviceNotFound.
func (s *Service) DeleteDevice(caller store.User, deviceID string) error {
	device, err := s.store.DeviceByID(deviceID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrDeviceNotFound
	}
	if err != nil {
		return err
	}
	if device.UserID != caller.ID && caller.Role != "admin" {
		return ErrForbidden
	}
	if err := s.store.DeleteDevice(deviceID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrDeviceNotFound
		}
		return err
	}
	return nil
}

// --- User management (Admin scope) -----------------------------------------
//
// These power the /users surface an Admin uses to manage Members (and further
// Admins) after the first-Admin bootstrap. Access enforcement (what a Member
// can browse/play) is a separate slice; this one only manages the User records.

// CreateUser mints a User with the given role (defaulting to Member when role
// is empty), hashing the password here so no plaintext leaves the caller. A
// username already held in any case yields ErrUsernameTaken; a username that
// breaks the rule (username.go), an unknown role, or a password that does not
// match the role yields ErrInvalidUser. The username is stored in NFC. ctx is
// threaded in for the KDF meter (password.go): this is an Admin-only endpoint,
// but it hashes, and every path into argon2 queues in the same line.
//
// The password rule is per-role and goes BOTH ways (ADR-0054): an Admin or a
// Member must have one, and a Remote User must NOT — a supplied password on the
// role is a mistake worth refusing rather than storing an inert secret nothing
// will ever verify. The username of a Remote User is the label the sharing Admin
// chose ("Brandon's server").
func (s *Service) CreateUser(ctx context.Context, username, password, role string) (store.User, error) {
	username, ok := normalizeUsername(localUsername(username))
	if !ok {
		return store.User{}, ErrInvalidUser
	}
	if role == "" {
		role = RoleMember
	}
	if !passwordRuleAdmits(role, password, false) {
		return store.User{}, ErrInvalidUser
	}
	// A Remote User stores the empty hash — the one state the schema's CHECK
	// admits for exactly this role. Nothing hashes here for it, so creating one
	// never queues on the KDF.
	hash := ""
	if password != "" {
		var err error
		hash, err = HashPasswordContext(ctx, password)
		if err != nil {
			return store.User{}, err
		}
	}
	user, err := s.store.CreateUser(uuid.NewString(), username, role, hash)
	if err != nil {
		if errors.Is(err, store.ErrUsernameHeld) || isUniqueViolation(err) {
			return store.User{}, ErrUsernameTaken
		}
		return store.User{}, err
	}
	return user, nil
}

// passwordRuleAdmits is CreateUser's per-role password rule, and the only place
// it is written. An Admin or a Member must have a password and a Remote User must
// NOT (ADR-0054) — with ONE relaxation: a person minted from a first-time
// External identity has no Local password, because its Sign-in provider is how
// it signs in (ADR-0063), and is a Member until a Group mapping makes it an
// Admin. fromExternalIdentity is true only on those paths (sign_in.go,
// group_mapping.go); the Admin /users surface always asks with false, so an
// Admin still cannot create a password-less Member or Admin by hand. An unknown
// role is never admitted.
func passwordRuleAdmits(role, password string, fromExternalIdentity bool) bool {
	switch role {
	case RoleAdmin:
		return password != "" || fromExternalIdentity
	case RoleMember:
		return password != "" || fromExternalIdentity
	case RoleRemote:
		return password == ""
	}
	return false
}

// Users lists every User (for the Admin user-management view).
func (s *Service) Users() ([]store.User, error) {
	return s.store.ListUsers()
}

// LastDeviceSeen reports, per User id, the most recent last-seen across that
// User's Devices; a User with no Device is absent from the map. It is what lets
// the Admin Users list say whether a `remote` User — a linked Server — has ever
// redeemed its Invite, and when it last spoke (ADR-0055 §4: the redeeming Server
// arrives as an ordinary Device with a real last-seen).
func (s *Service) LastDeviceSeen() (map[string]string, error) {
	return s.store.LastDeviceSeenByUser()
}

// User returns one User by id, or ErrUserNotFound.
func (s *Service) User(id string) (store.User, error) {
	u, err := s.store.UserByID(id)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, ErrUserNotFound
	}
	return u, err
}

// SetPassword resets a User's password (Admin recovery) and ends every session
// the User holds — bearer tokens, stream tokens, approved device pairings — in the
// same transaction as the change, so nothing established under the old password
// survives it. ErrInvalidUser for an empty password; ErrUserNotFound for an
// unknown User. ctx is threaded in for the KDF meter (password.go), same as
// CreateUser.
func (s *Service) SetPassword(ctx context.Context, id, password string) error {
	if password == "" {
		return ErrInvalidUser
	}
	hash, err := HashPasswordContext(ctx, password)
	if err != nil {
		return err
	}
	if err := s.store.SetUserPassword(id, hash); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrUserNotFound
		}
		return err
	}
	return nil
}

// ErrNoLocalPassword: the User holds no Local password to change (an External-only
// User); setting a first one is not a self-service act.
var ErrNoLocalPassword = errors.New("auth: user has no local password")

// ChangeOwnPassword sets userID's Local password to newPassword once current
// proves it, then ends every session the User holds except the one making the
// request (session, its raw bearer token) and the stream tokens of the Playback
// sessions in keepStreamSessions (the caller Device's). The password and the
// revocations commit together or not at all. The proof goes through CheckReauth, so
// a wrong one is ErrReauthRequired and charged against the login limiter. A
// `remote` User is ErrForbidden; a User with no Local password is
// ErrNoLocalPassword; an empty newPassword is ErrInvalidUser.
func (s *Service) ChangeOwnPassword(ctx context.Context, userID, session string, keepStreamSessions []string, current, newPassword, clientIP string) error {
	user, err := s.store.UserByID(userID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	if user.Role == RoleRemote {
		return ErrForbidden
	}
	if user.PasswordHash == "" {
		return ErrNoLocalPassword
	}
	if newPassword == "" {
		return ErrInvalidUser
	}
	if err := s.CheckReauth(ctx, userID, session, Reauth{LocalPassword: current}, clientIP); err != nil {
		return err
	}
	hash, err := HashPasswordContext(ctx, newPassword)
	if err != nil {
		return err
	}
	if err := s.store.SetPasswordEndingOtherSessions(userID, hash, hashToken(session), keepStreamSessions); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrUserNotFound
		}
		return err
	}
	return nil
}

// CheckRoleChange is the guard every future role change must pass: a User may
// move between admin and member, and may never cross the `remote` boundary in
// either direction (ADR-0054). A linked Server is created remote and dies remote
// — promoting one would hand a stranger's machine a person's surface (a
// password reset, the roster, watch state), and demoting a person into one would
// silently strip theirs.
//
// There is NO role-change endpoint today, and this function is why that fact is
// safe rather than merely true: whoever adds `PUT /users/{id}/role` finds the
// rule already written, already tested, and already mapped to its wire code
// (422 ROLE_CHANGE), instead of rediscovering it. A change that moves nothing
// (from == to) is not a change and passes; an unknown target role is
// ErrInvalidUser, the same answer CreateUser gives it.
func CheckRoleChange(from, to string) error {
	if to != RoleAdmin && to != RoleMember && to != RoleRemote {
		return ErrInvalidUser
	}
	if from == to {
		return nil
	}
	if from == RoleRemote || to == RoleRemote {
		return ErrRoleChange
	}
	return nil
}

// DeleteUser removes a User, cascading their Devices, tokens, and watch state.
// It refuses to delete the final Admin (ErrLastAdmin) so the server can never be
// orphaned, and the final Admin holding a Local password
// (ErrLastLocalPasswordAdmin) so it can never be locked out by a directory that
// is down (ADR-0063 decision 5). Counting Admins of any kind is not that guard: a
// password-less Admin a Group mapping made counts as one, and could delete the
// last Admin who can sign in with the network down. Deleting a password-less
// Admin never lowers the count that matters, so only the first rule applies to
// one. ErrUserNotFound for an unknown User.
func (s *Service) DeleteUser(id string) error {
	u, err := s.store.UserByID(id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	if u.Role == RoleAdmin && u.PasswordHash != "" {
		n, err := s.store.CountLocalPasswordAdmins()
		if err != nil {
			return err
		}
		if n <= 1 {
			return ErrLastLocalPasswordAdmin
		}
	}
	if u.Role == RoleAdmin {
		n, err := s.store.CountAdmins()
		if err != nil {
			return err
		}
		if n <= 1 {
			return ErrLastAdmin
		}
	}
	// The counts above answer for this delete alone; the one that deletes takes
	// them again, so two deletes at once cannot both pass.
	if err := s.store.DeleteUserKeepingAnAdmin(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrUserNotFound
		}
		if errors.Is(err, store.ErrWouldLeaveNoAdmin) {
			if u.PasswordHash != "" {
				return ErrLastLocalPasswordAdmin
			}
			return ErrLastAdmin
		}
		return err
	}
	// What was live for them is judged again, and a User who no longer exists may see
	// nothing: their Online source sessions end with them.
	if s.onAccessChange != nil {
		s.onAccessChange(id)
	}
	return nil
}

// isUniqueViolation reports whether err is a SQLite UNIQUE-constraint failure
// (the username collision). The driver surfaces it only as a message, so we
// match on it — the same pragmatic check the setup handler already uses.
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE")
}
