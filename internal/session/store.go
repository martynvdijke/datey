package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/session"
	"github.com/datey/datey/ent/user"
)

const (
	TokenLength = 32
	CookieName  = "session"
	// DefaultTTL is the default session lifetime (90 days). It can be
	// overridden with the SESSION_TTL environment variable (a Go duration such
	// as 2160h).
	DefaultTTL = 90 * 24 * time.Hour
)

// TTLFromEnv parses SESSION_TTL as a Go duration. Unset, invalid or
// non-positive values fall back to DefaultTTL.
func TTLFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SESSION_TTL"))
	if raw == "" {
		return DefaultTTL
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return DefaultTTL
	}
	return d
}

type Store struct {
	client *ent.Client
	ttl    time.Duration
}

func NewStore(client *ent.Client) *Store {
	return NewStoreWithTTL(client, TTLFromEnv())
}

// NewStoreWithTTL builds a store with an explicit session lifetime. Non-positive
// values fall back to DefaultTTL.
func NewStoreWithTTL(client *ent.Client, ttl time.Duration) *Store {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Store{client: client, ttl: ttl}
}

// TTL returns the configured session lifetime.
func (s *Store) TTL() time.Duration {
	if s == nil || s.ttl <= 0 {
		return DefaultTTL
	}
	return s.ttl
}

// GenerateToken creates a cryptographically random token and returns the raw token and its SHA-256 hash.
func GenerateToken() (string, string, error) {
	b := make([]byte, TokenLength)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("generate token: %w", err)
	}
	raw := hex.EncodeToString(b)
	hash := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(hash[:]), nil
}

// Create creates a new session for the given user and returns the raw token.
func (s *Store) Create(ctx context.Context, userID int) (string, error) {
	raw, hash, err := GenerateToken()
	if err != nil {
		return "", err
	}

	now := time.Now()
	_, err = s.client.Session.Create().
		SetTokenHash(hash).
		SetUserID(userID).
		SetExpiresAt(now.Add(s.TTL())).
		SetCreatedAt(now).
		Save(ctx)
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}

	return raw, nil
}

// GetByToken looks up a session by its raw token. Returns the session if valid and not expired.
// A session whose remaining lifetime is below half the TTL is extended
// (sliding expiration); callers that can refresh the cookie should use
// GetByTokenWithRefresh.
func (s *Store) GetByToken(ctx context.Context, rawToken string) (*ent.Session, error) {
	sess, _, err := s.GetByTokenWithRefresh(ctx, rawToken)
	return sess, err
}

// GetByTokenWithRefresh behaves like GetByToken and also reports whether the
// session's expiry was extended by the sliding-expiration rule (remaining
// lifetime < TTL/2), so the caller can refresh the session cookie.
func (s *Store) GetByTokenWithRefresh(ctx context.Context, rawToken string) (*ent.Session, bool, error) {
	hash := sha256.Sum256([]byte(rawToken))
	hashStr := hex.EncodeToString(hash[:])

	sess, err := s.client.Session.Query().
		Where(session.TokenHashEQ(hashStr)).
		WithUser().
		Only(ctx)
	if err != nil {
		return nil, false, err
	}

	now := time.Now()
	ttl := s.TTL()
	if now.After(sess.ExpiresAt) {
		// Session expired — clean it up
		if err := s.client.Session.DeleteOne(sess).Exec(ctx); err != nil {
			slog.Warn("delete expired session", "error", err)
		}
		return nil, false, fmt.Errorf("session expired")
	}

	extended := false
	if sess.ExpiresAt.Sub(now) < ttl/2 {
		newExpiry := now.Add(ttl)
		if err := s.client.Session.UpdateOneID(sess.ID).
			SetExpiresAt(newExpiry).
			Exec(ctx); err != nil {
			slog.Warn("extend session expiry", "error", err)
		} else {
			sess.ExpiresAt = newExpiry
			extended = true
		}
	}

	return sess, extended, nil
}

// Delete removes a session by raw token.
func (s *Store) Delete(ctx context.Context, rawToken string) error {
	hash := sha256.Sum256([]byte(rawToken))
	hashStr := hex.EncodeToString(hash[:])

	_, err := s.client.Session.Delete().
		Where(session.TokenHashEQ(hashStr)).
		Exec(ctx)
	return err
}

// DeleteByUserID removes all sessions for a given user.
func (s *Store) DeleteByUserID(ctx context.Context, userID int) error {
	_, err := s.client.Session.Delete().
		Where(session.HasUserWith(user.IDEQ(userID))).
		Exec(ctx)
	return err
}

// CleanupExpired removes all expired sessions from the database.
func (s *Store) CleanupExpired(ctx context.Context) (int, error) {
	deleted, err := s.client.Session.Delete().
		Where(session.ExpiresAtLT(time.Now())).
		Exec(ctx)
	return deleted, err
}

// SetCookieWithTTL sets the session cookie on the response with the given
// lifetime (MaxAge and Expires).
func SetCookieWithTTL(w http.ResponseWriter, token string, secure bool, ttl time.Duration) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
	})
}

// SetCookieWithRefresh sets the session cookie for this store's TTL (MaxAge and
// Expires reflect SESSION_TTL).
func (s *Store) SetCookie(w http.ResponseWriter, token string, secure bool) {
	SetCookieWithTTL(w, token, secure, s.TTL())
}

// SetCookie sets the session cookie on the response using SESSION_TTL from the
// environment (falling back to DefaultTTL).
func SetCookie(w http.ResponseWriter, token string, secure bool) {
	SetCookieWithTTL(w, token, secure, TTLFromEnv())
}

// ClearCookie clears the session cookie.
func ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// ReadCookie reads the session token from the request cookie.
func ReadCookie(r *http.Request) (string, error) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return "", err
	}
	if c.Value == "" {
		return "", fmt.Errorf("empty session cookie")
	}
	return c.Value, nil
}
