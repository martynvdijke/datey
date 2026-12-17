package session

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/enttest"
	"github.com/datey/datey/ent/user"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

func newTestSessionStore(t *testing.T) *Store {
	t.Helper()
	client := enttest.Open(t, dialect.SQLite, "file:test_session_store?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { client.Close() })
	return NewStore(client)
}

func seedUser(t *testing.T, store *Store) int {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	u, err := store.client.User.Create().
		SetUsername("testuser").
		SetPasswordHash(string(hash)).
		SetRole(user.RoleAdmin).
		SetCreatedAt(time.Now()).
		SetUpdatedAt(time.Now()).
		Save(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u.ID
}

func TestGenerateToken(t *testing.T) {
	raw, hash, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if raw == "" {
		t.Error("expected non-empty raw token")
	}
	if hash == "" {
		t.Error("expected non-empty hash")
	}
	if raw == hash {
		t.Error("raw and hash should differ")
	}
}

func TestCreateAndGetByToken(t *testing.T) {
	store := newTestSessionStore(t)
	userID := seedUser(t, store)

	token, err := store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if token == "" {
		t.Fatal("expected non-empty token")
	}

	sess, err := store.GetByToken(context.Background(), token)
	if err != nil {
		t.Fatalf("GetByToken: %v", err)
	}
	if sess == nil {
		t.Fatal("expected session")
	}
}

func TestGetByToken_Invalid(t *testing.T) {
	store := newTestSessionStore(t)

	_, err := store.GetByToken(context.Background(), "invalid-token")
	if err == nil {
		t.Fatal("expected error for invalid token")
	}
}

func TestDelete(t *testing.T) {
	store := newTestSessionStore(t)
	userID := seedUser(t, store)

	token, err := store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := store.Delete(context.Background(), token); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = store.GetByToken(context.Background(), token)
	if err == nil {
		t.Error("expected error after delete")
	}
}

func TestDeleteByUserID(t *testing.T) {
	store := newTestSessionStore(t)
	userID := seedUser(t, store)

	_, err := store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("Create session 1: %v", err)
	}
	_, err = store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("Create session 2: %v", err)
	}

	if err := store.DeleteByUserID(context.Background(), userID); err != nil {
		t.Fatalf("DeleteByUserID: %v", err)
	}

	// Verify cleanup - list sessions should return 0
	count, err := store.client.Session.Query().Count(context.Background())
	if err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 sessions, got %d", count)
	}
}

func TestCleanupExpired(t *testing.T) {
	store := newTestSessionStore(t)
	userID := seedUser(t, store)

	// Create expired session (write directly to db to set past expiry)
	_, hash, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	_, err = store.client.Session.Create().
		SetTokenHash(hash).
		SetUserID(userID).
		SetExpiresAt(time.Now().Add(-1 * time.Hour)).
		SetCreatedAt(time.Now()).
		Save(context.Background())
	if err != nil {
		t.Fatalf("create expired session: %v", err)
	}

	// Create valid session
	_, err = store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("create valid session: %v", err)
	}

	deleted, err := store.CleanupExpired(context.Background())
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if deleted != 1 {
		t.Errorf("expected 1 deleted, got %d", deleted)
	}

	// Verify the valid session still exists
	count, err := store.client.Session.Query().Count(context.Background())
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1 remaining session, got %d", count)
	}
}

func TestCookie_SetCookie(t *testing.T) {
	w := httptest.NewRecorder()
	SetCookie(w, "test-token", true)

	resp := w.Result()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != "session" {
		t.Errorf("expected name 'session', got %q", c.Name)
	}
	if c.Value != "test-token" {
		t.Errorf("expected value 'test-token', got %q", c.Value)
	}
	if !c.HttpOnly {
		t.Error("expected HttpOnly")
	}
	if !c.Secure {
		t.Error("expected Secure")
	}
	if c.MaxAge != int(DefaultTTL.Seconds()) {
		t.Errorf("expected MaxAge %d, got %d", int(DefaultTTL.Seconds()), c.MaxAge)
	}
	if c.Expires.IsZero() {
		t.Error("expected Expires to be set")
	}
}

func TestCookie_ClearCookie(t *testing.T) {
	w := httptest.NewRecorder()
	ClearCookie(w)

	resp := w.Result()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != "session" {
		t.Errorf("expected name 'session', got %q", c.Name)
	}
	if c.MaxAge != -1 {
		t.Errorf("expected MaxAge -1, got %d", c.MaxAge)
	}
}

func TestCookie_ReadCookie(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: "session", Value: "my-token"})

	token, err := ReadCookie(req)
	if err != nil {
		t.Fatalf("ReadCookie: %v", err)
	}
	if token != "my-token" {
		t.Errorf("expected 'my-token', got %q", token)
	}
}

func TestCookie_ReadCookie_Missing(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)

	_, err := ReadCookie(req)
	if err == nil {
		t.Fatal("expected error for missing cookie")
	}
}

func TestTTLFromEnv(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("SESSION_TTL", "")
		if got := TTLFromEnv(); got != DefaultTTL {
			t.Fatalf("got %v, want %v", got, DefaultTTL)
		}
	})
	t.Run("valid", func(t *testing.T) {
		t.Setenv("SESSION_TTL", "72h")
		if got := TTLFromEnv(); got != 72*time.Hour {
			t.Fatalf("got %v, want 72h", got)
		}
	})
	for _, raw := range []string{"nonsense", "0s", "-1h"} {
		t.Run("fallback "+raw, func(t *testing.T) {
			t.Setenv("SESSION_TTL", raw)
			if got := TTLFromEnv(); got != DefaultTTL {
				t.Fatalf("got %v, want %v", got, DefaultTTL)
			}
		})
	}
}

func TestCreate_UsesConfiguredTTL(t *testing.T) {
	store := NewStoreWithTTL(newTestSessionStoreClient(t), 12*time.Hour)
	userID := seedUser(t, store)
	before := time.Now()
	token, err := store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	sess, err := store.GetByToken(context.Background(), token)
	if err != nil {
		t.Fatalf("GetByToken: %v", err)
	}
	want := before.Add(12 * time.Hour)
	if diff := sess.ExpiresAt.Sub(want); diff < -time.Minute || diff > time.Minute {
		t.Fatalf("expires_at = %v, want near %v", sess.ExpiresAt, want)
	}
}

func TestSetCookie_UsesConfiguredTTL(t *testing.T) {
	store := NewStoreWithTTL(newTestSessionStoreClient(t), 2*time.Hour)
	w := httptest.NewRecorder()
	store.SetCookie(w, "tok", false)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	if cookies[0].MaxAge != 7200 {
		t.Fatalf("MaxAge = %d, want 7200", cookies[0].MaxAge)
	}
	if cookies[0].Expires.IsZero() {
		t.Fatal("expected Expires to be set")
	}
}

func TestGetByToken_SlidingExpiration(t *testing.T) {
	store := NewStoreWithTTL(newTestSessionStoreClient(t), 24*time.Hour)
	userID := seedUser(t, store)
	token, err := store.Create(context.Background(), userID)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	sess, err := store.GetByToken(context.Background(), token)
	if err != nil {
		t.Fatalf("GetByToken: %v", err)
	}

	// Move expiry inside the second half of the TTL: lookup must extend it.
	soon := time.Now().Add(2 * time.Hour)
	if err := store.client.Session.UpdateOneID(sess.ID).SetExpiresAt(soon).Exec(context.Background()); err != nil {
		t.Fatalf("set expires_at: %v", err)
	}
	before := time.Now()
	extendedSess, extended, err := store.GetByTokenWithRefresh(context.Background(), token)
	if err != nil {
		t.Fatalf("GetByTokenWithRefresh: %v", err)
	}
	if !extended {
		t.Fatal("expected session to be extended")
	}
	wantMin := before.Add(24 * time.Hour).Add(-time.Minute)
	wantMax := before.Add(24 * time.Hour).Add(time.Minute)
	if extendedSess.ExpiresAt.Before(wantMin) || extendedSess.ExpiresAt.After(wantMax) {
		t.Fatalf("extended expiry = %v, want near %v", extendedSess.ExpiresAt, before.Add(24*time.Hour))
	}
	// Persisted in the database too.
	reloaded, err := store.client.Session.Get(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("reload session: %v", err)
	}
	if !reloaded.ExpiresAt.After(soon.Add(20 * time.Hour)) {
		t.Fatalf("db expiry not extended: %v", reloaded.ExpiresAt)
	}

	// A fresh session (remaining > TTL/2) is not extended.
	_, extended, err = store.GetByTokenWithRefresh(context.Background(), token)
	if err != nil {
		t.Fatalf("GetByTokenWithRefresh second: %v", err)
	}
	if extended {
		t.Fatal("fresh session should not be extended")
	}
}

func TestGetByToken_ExpiredRejectedAndDeleted(t *testing.T) {
	store := NewStoreWithTTL(newTestSessionStoreClient(t), 24*time.Hour)
	userID := seedUser(t, store)
	raw, hash, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	sess, err := store.client.Session.Create().
		SetTokenHash(hash).
		SetUserID(userID).
		SetExpiresAt(time.Now().Add(-time.Minute)).
		SetCreatedAt(time.Now().Add(-25 * time.Hour)).
		Save(context.Background())
	if err != nil {
		t.Fatalf("create expired session: %v", err)
	}
	if _, err := store.GetByToken(context.Background(), raw); err == nil {
		t.Fatal("expected expired session error")
	}
	if _, err := store.client.Session.Get(context.Background(), sess.ID); err == nil {
		t.Fatal("expected expired session to be deleted")
	}
}

func newTestSessionStoreClient(t *testing.T) *ent.Client {
	t.Helper()
	client := enttest.Open(t, dialect.SQLite, fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1", strings.ReplaceAll(t.Name(), "/", "_")))
	t.Cleanup(func() { client.Close() })
	return client
}
