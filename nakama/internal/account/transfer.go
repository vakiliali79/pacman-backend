// Package account holds the Phase 7 account-transfer codes (pacman-client
// docs/phase7-plan.md, D2): an old device creates a one-time code, a new
// device claims it and is linked to the same account. Only a SHA-256 of the
// code is stored; codes expire after CodeTTL and are used once.
package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"math/big"
	"strings"
	"time"
)

const (
	// Alphabet: capitals and digits without the look-alikes 0 O 1 I L.
	Alphabet      = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	CodeLen       = 10 // 31^10 ≈ 2^49.5
	CodeTTL       = 10 * time.Minute
	MaxCodesHour  = 10 // codes one account may create per hour
	MaxClaimsHour = 10 // failed claims one account may make per hour
	MaxDevices    = 5  // devices linked to one account
)

var (
	ErrCode        = errors.New("invalid_code")
	ErrRateLimited = errors.New("rate_limited")
)

// NewCode returns a random code, formatted "ABCDE-FGHJK".
func NewCode() (string, error) {
	var b strings.Builder
	n := big.NewInt(int64(len(Alphabet)))
	for i := 0; i < CodeLen; i++ {
		if i == CodeLen/2 {
			b.WriteByte('-')
		}
		k, err := rand.Int(rand.Reader, n)
		if err != nil {
			return "", err
		}
		b.WriteByte(Alphabet[k.Int64()])
	}
	return b.String(), nil
}

// Normalize turns typed input into the canonical code (upper case, no
// spaces or dashes); ErrCode if it cannot be a code.
func Normalize(s string) (string, error) {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(s))
	if len(s) != CodeLen {
		return "", ErrCode
	}
	for _, c := range s {
		if !strings.ContainsRune(Alphabet, c) {
			return "", ErrCode
		}
	}
	return s, nil
}

// Hash is what the database stores for a normalised code.
func Hash(normalized string) []byte {
	h := sha256.Sum256([]byte("arena-transfer:" + normalized))
	return h[:]
}

// Create stores a new code for uid and invalidates the user's earlier ones.
func Create(ctx context.Context, db *sql.DB, uid string, now time.Time) (code string, expires time.Time, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('arena_transfer:' || $1))`, uid); err != nil {
		return "", time.Time{}, err
	}
	var recent int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM arena.account_transfer WHERE user_id = $1 AND created_at > now() - interval '1 hour'`, uid).Scan(&recent); err != nil {
		return "", time.Time{}, err
	}
	if recent >= MaxCodesHour {
		return "", time.Time{}, ErrRateLimited
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM arena.account_transfer WHERE user_id = $1 AND created_at < now() - interval '1 day'`, uid); err != nil {
		return "", time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE arena.account_transfer SET used_at = now() WHERE user_id = $1 AND used_at IS NULL`, uid); err != nil {
		return "", time.Time{}, err
	}
	if code, err = NewCode(); err != nil {
		return "", time.Time{}, err
	}
	norm, _ := Normalize(code)
	expires = now.Add(CodeTTL).UTC().Truncate(time.Second)
	if _, err := tx.ExecContext(ctx, `INSERT INTO arena.account_transfer (code_hash, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4)`,
		Hash(norm), uid, now.UTC(), expires); err != nil {
		return "", time.Time{}, err
	}
	return code, expires, tx.Commit()
}

// Consume marks a valid code used and returns its account. Unknown, expired
// and used codes give ErrCode. The claim is committed before the caller
// changes any account, so a code works once even under concurrent claims.
func Consume(ctx context.Context, db *sql.DB, code string, now time.Time) (string, error) {
	norm, err := Normalize(code)
	if err != nil {
		return "", err
	}
	var uid string
	err = db.QueryRowContext(ctx, `UPDATE arena.account_transfer SET used_at = $2
		WHERE code_hash = $1 AND used_at IS NULL AND expires_at > $2 RETURNING user_id::text`, Hash(norm), now.UTC()).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCode
	}
	return uid, err
}

// Release makes a consumed code usable again (when the claim could not go
// ahead for a reason that is not the code's fault).
func Release(ctx context.Context, db *sql.DB, code string) error {
	norm, err := Normalize(code)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE arena.account_transfer SET used_at = NULL WHERE code_hash = $1`, Hash(norm))
	return err
}

// FailedClaims counts the user's failed claims in the last hour.
func FailedClaims(ctx context.Context, db *sql.DB, uid string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM arena.audit_event WHERE user_id = $1 AND kind = 'transfer_claim_failed'
		AND created_at > now() - interval '1 hour'`, uid).Scan(&n)
	return n, err
}

// Audit writes an audit event.
func Audit(ctx context.Context, db *sql.DB, uid, kind string, severity int, details string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO arena.audit_event (user_id, kind, severity, details) VALUES ($1, $2, $3, $4::jsonb)`,
		uid, kind, severity, details)
	return err
}
