package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound is returned by store lookups when no matching row exists. Callers
// translate it into the appropriate API response (e.g. 401 for an unknown
// token, 404 for an unknown device).
var ErrNotFound = errors.New("store: not found")

// User is a person with credentials on this server (CONTEXT.md). The first
// Admin is bootstrapped via the claim token (CreateAdmin); every later User —
// Admin or Member — is minted through CreateUser by an existing Admin.
type User struct {
	ID           string
	Username     string
	Role         string
	PasswordHash string
	CreatedAt    string
}

// Device is a first-class, named client installation belonging to a User,
// deduplicated per User by its stable ClientID (CONTEXT.md, ADR-0015).
type Device struct {
	ID         string
	UserID     string
	ClientID   string
	Name       string
	Platform   string
	CreatedAt  string
	LastSeenAt string
}

// CreateAdmin inserts the first Admin User with the given pre-hashed password.
// It is the only User-creating path this slice exposes; role is fixed to
// "admin". A username already held in any case is ErrUsernameHeld (see
// CreateUser).
func (db *DB) CreateAdmin(id, username, passwordHash string) (User, error) {
	if err := db.insertUserUnderUniqueName(username,
		`INSERT INTO users (id, username, role, password_hash) VALUES (?, ?, 'admin', ?)`,
		id, username, passwordHash,
	); err != nil {
		return User{}, fmt.Errorf("store: creating admin: %w", err)
	}
	return db.UserByID(id)
}

// CreateUser inserts a User with the given role and pre-hashed password — the
// management path an Admin uses to add Members (and further Admins) after the
// first-Admin bootstrap. role must be a known value ('admin' or 'member'); the
// caller validates it. A username already held here, compared without regard
// to case (UsernameKey), is ErrUsernameHeld, for the caller to map (the api
// layer answers 409).
func (db *DB) CreateUser(id, username, role, passwordHash string) (User, error) {
	if err := db.insertUserUnderUniqueName(username,
		`INSERT INTO users (id, username, role, password_hash) VALUES (?, ?, ?, ?)`,
		id, username, role, passwordHash,
	); err != nil {
		return User{}, fmt.Errorf("store: creating user: %w", err)
	}
	return db.UserByID(id)
}

// insertUserUnderUniqueName runs the users insert only when no User holds
// username in any case, in one transaction with the check.
func (db *DB) insertUserUnderUniqueName(username, insert string, args ...any) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if held, err := usernameHeldFolded(tx, username); err != nil {
		return err
	} else if held {
		return ErrUsernameHeld
	}
	if _, err := tx.Exec(insert, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// ListUsers returns every User, oldest first then by username for a stable
// order. The password hash is loaded (callers project away anything secret).
func (db *DB) ListUsers() ([]User, error) {
	rows, err := db.Query(
		`SELECT id, username, role, COALESCE(password_hash, ''), created_at
		   FROM users ORDER BY created_at, username`)
	if err != nil {
		return nil, fmt.Errorf("store: listing users: %w", err)
	}
	defer rows.Close()

	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.PasswordHash, &u.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: scanning user: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountAdmins returns how many Users hold the Admin role — the input to the
// last-Admin guard (the server must never be left with no one who can manage
// it).
func (db *DB) CountAdmins() (int, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: counting admins: %w", err)
	}
	return n, nil
}

// SetUserPassword replaces a User's password hash (Admin password reset) and ends
// every session the User holds, in one transaction: a reset is recovery, and a
// session established under the old credential must not outlive it. Sessions are
// those DeleteSessionsForUser revokes (bearer tokens, stream tokens, approved
// device pairings); the Devices themselves stay. ErrNotFound if no such User, in
// which case nothing is changed.
func (db *DB) SetUserPassword(id, passwordHash string) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("store: setting user password: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, id)
	if err != nil {
		return fmt.Errorf("store: setting user password: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: setting user password: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	if err := deleteSessionsForUser(tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: setting user password: %w", err)
	}
	return nil
}

// DeleteUser removes a User by id. Its Devices, tokens, and watch state cascade
// away via their ON DELETE CASCADE foreign keys, so this is a total, immediate
// revocation. ErrNotFound if no such User.
func (db *DB) DeleteUser(id string) error {
	res, err := db.Exec(`DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: deleting user: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: deleting user: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UserByUsername looks up a User by username, returning ErrNotFound if absent.
func (db *DB) UserByUsername(username string) (User, error) {
	return db.scanUser(db.QueryRow(
		`SELECT id, username, role, COALESCE(password_hash, ''), created_at
		   FROM users WHERE username = ?`, username))
}

// UsersByUsernameKey returns every User whose username has the given
// UsernameKey — one, normally; more only for Users stored before usernames were
// unique regardless of case.
func (db *DB) UsersByUsernameKey(key string) ([]User, error) {
	users, err := db.ListUsers()
	if err != nil {
		return nil, err
	}
	var out []User
	for _, u := range users {
		if UsernameKey(u.Username) == key {
			out = append(out, u)
		}
	}
	return out, nil
}

// UserByID looks up a User by id, returning ErrNotFound if absent.
func (db *DB) UserByID(id string) (User, error) {
	return db.scanUser(db.QueryRow(
		`SELECT id, username, role, COALESCE(password_hash, ''), created_at
		   FROM users WHERE id = ?`, id))
}

func (db *DB) scanUser(row *sql.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Username, &u.Role, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("store: scanning user: %w", err)
	}
	return u, nil
}

// UpsertDevice reuses the existing Device for (userID, clientID) if present —
// refreshing its name, platform, and last-seen — or creates a new one with
// newID otherwise. This is the clientId dedup contract (ADR-0015): re-login
// from a stable clientId never produces a duplicate Device. It returns the
// resolved Device row.
func (db *DB) UpsertDevice(newID, userID, clientID, name, platform string) (Device, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(
		`INSERT INTO devices (id, user_id, client_id, name, platform, last_seen_at)
		      VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, client_id)
		 DO UPDATE SET name = excluded.name,
		               platform = excluded.platform,
		               last_seen_at = excluded.last_seen_at`,
		newID, userID, clientID, name, platform, now,
	)
	if err != nil {
		return Device{}, fmt.Errorf("store: upserting device: %w", err)
	}
	return db.deviceBy(`user_id = ? AND client_id = ?`, userID, clientID)
}

// DevicesByUser lists a User's Devices, most-recently-seen first.
func (db *DB) DevicesByUser(userID string) ([]Device, error) {
	rows, err := db.Query(
		`SELECT id, user_id, client_id, name, platform, created_at, last_seen_at
		   FROM devices WHERE user_id = ? ORDER BY last_seen_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: listing devices: %w", err)
	}
	defer rows.Close()

	var out []Device
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.UserID, &d.ClientID, &d.Name, &d.Platform, &d.CreatedAt, &d.LastSeenAt); err != nil {
			return nil, fmt.Errorf("store: scanning device: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// LastDeviceSeenByUser returns, keyed by User id, the most recent last-seen
// across that User's Devices. A User with no Device is ABSENT from the map
// rather than present with an empty string, so "never seen" is one lookup and
// not a second comparison.
//
// One grouped query rather than a DevicesByUser per row: the Admin Users list
// wants this for every User at once (it is what tells a `remote` User —
// a linked Server — apart from one that has never redeemed its Invite), and an
// N+1 there would grow with the roster.
//
// MAX() over the TEXT column is a lexical comparison, which is exactly what
// DevicesByUser's ORDER BY already relies on: every write goes through
// UpsertDevice/LookupToken, which format UTC RFC3339 (fixed width, so lexical
// order is chronological order).
func (db *DB) LastDeviceSeenByUser() (map[string]string, error) {
	rows, err := db.Query(
		`SELECT user_id, MAX(last_seen_at) FROM devices GROUP BY user_id`)
	if err != nil {
		return nil, fmt.Errorf("store: listing device last-seen: %w", err)
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var userID string
		var seen sql.NullString
		if err := rows.Scan(&userID, &seen); err != nil {
			return nil, fmt.Errorf("store: scanning device last-seen: %w", err)
		}
		if seen.Valid {
			out[userID] = seen.String
		}
	}
	return out, rows.Err()
}

// DeviceByID looks up a single Device by id, returning ErrNotFound if absent.
func (db *DB) DeviceByID(id string) (Device, error) {
	return db.deviceBy(`id = ?`, id)
}

func (db *DB) deviceBy(where string, args ...any) (Device, error) {
	var d Device
	err := db.QueryRow(
		`SELECT id, user_id, client_id, name, platform, created_at, last_seen_at
		   FROM devices WHERE `+where, args...,
	).Scan(&d.ID, &d.UserID, &d.ClientID, &d.Name, &d.Platform, &d.CreatedAt, &d.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("store: scanning device: %w", err)
	}
	return d, nil
}

// DeleteDevice removes a Device and (via ON DELETE CASCADE) all of its tokens,
// revoking access for that Device immediately. It returns ErrNotFound if no
// such Device exists.
func (db *DB) DeleteDevice(id string) error {
	res, err := db.Exec(`DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: deleting device: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: deleting device: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// InsertToken records an opaque bearer token by its hash, bound to a Device and
// User. The raw token is never stored; only tokenHash reaches the database
// (ADR-0015).
func (db *DB) InsertToken(tokenHash, deviceID, userID string) error {
	_, err := db.Exec(
		`INSERT INTO auth_tokens (token_hash, device_id, user_id) VALUES (?, ?, ?)`,
		tokenHash, deviceID, userID,
	)
	if err != nil {
		return fmt.Errorf("store: inserting token: %w", err)
	}
	return nil
}

// TokenIdentity is the (User, Device) a valid token resolves to, returned by
// LookupToken for the auth middleware to attach to the request context.
type TokenIdentity struct {
	User   User
	Device Device
}

// LookupToken resolves a token hash to its User and Device, returning
// ErrNotFound if the token is unknown or has been revoked (its row deleted).
// It also refreshes the Device's last-seen timestamp as a side effect, at most
// once per lastSeenTouchInterval: this runs on every authenticated request, and an
// unconditional write would cost a WAL commit per request on the single connection.
func (db *DB) LookupToken(tokenHash string) (TokenIdentity, error) {
	var u User
	var d Device
	err := db.QueryRow(
		`SELECT u.id, u.username, u.role, COALESCE(u.password_hash, ''), u.created_at,
		        d.id, d.user_id, d.client_id, d.name, d.platform, d.created_at, d.last_seen_at
		   FROM auth_tokens t
		   JOIN users   u ON u.id = t.user_id
		   JOIN devices d ON d.id = t.device_id
		  WHERE t.token_hash = ?`, tokenHash,
	).Scan(&u.ID, &u.Username, &u.Role, &u.PasswordHash, &u.CreatedAt,
		&d.ID, &d.UserID, &d.ClientID, &d.Name, &d.Platform, &d.CreatedAt, &d.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenIdentity{}, ErrNotFound
	}
	if err != nil {
		return TokenIdentity{}, fmt.Errorf("store: looking up token: %w", err)
	}

	// Best-effort liveness touch; a failure here must not fail the request.
	now := time.Now().UTC()
	_, _ = db.Exec(`UPDATE devices SET last_seen_at = ? WHERE id = ? AND last_seen_at < ?`,
		now.Format(time.RFC3339), d.ID, now.Add(-lastSeenTouchInterval).Format(time.RFC3339))

	return TokenIdentity{User: u, Device: d}, nil
}

// lastSeenTouchInterval is how stale a Device's last-seen may get before a token
// lookup rewrites it.
const lastSeenTouchInterval = time.Minute

// DeleteToken revokes a single token by its hash (logout). It is a no-op if the
// token is already gone.
func (db *DB) DeleteToken(tokenHash string) error {
	if _, err := db.Exec(`DELETE FROM auth_tokens WHERE token_hash = ?`, tokenHash); err != nil {
		return fmt.Errorf("store: deleting token: %w", err)
	}
	return nil
}
