package auth

import (
	"context"
	"errors"
	"testing"
)

func TestSuspensionEndsSessionsAndBlocksSignIn(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	hash, err := HashPassword(ctx, "right password")
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"sus-owner", "sus-kid", "sus-other"}
	clean := func() {
		for _, id := range ids {
			pool.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1", id)
			pool.Exec(ctx, "DELETE FROM users WHERE id = $1", id)
			pool.Exec(ctx, "DELETE FROM profile_accounts WHERE profile_id = $1", id)
		}
	}
	clean()
	t.Cleanup(clean)
	for _, id := range ids {
		owner := id
		if id == "sus-kid" {
			owner = "sus-owner"
		}
		if _, err := pool.Exec(ctx, "INSERT INTO profile_accounts (profile_id, owner_user_id, display_name, is_default, last_used_at, created_at, updated_at) VALUES ($1, $2, $1, $1 = $2, 0, 0, 0)", id, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO users (id, email, password_hash, name, role, created_at, updated_at) VALUES ($1, $1 || '@example.com', $2, $1, 'user', 0, 0)", id, hash); err != nil {
			t.Fatal(err)
		}
	}
	s := NewService(pool, "secret", SessionConfig{RefreshTTL: guestTTL})
	open := map[string]Tokens{}
	for _, id := range ids {
		if open[id], err = s.Issue(ctx, id, ""); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := s.Verify(ctx, open[id].Access); !ok {
			t.Fatalf("%s is not signed in", id)
		}
	}

	if found, err := s.SetSuspended(ctx, "sus-owner", true); !found || err != nil {
		t.Fatal(found, err)
	}
	for _, id := range ids {
		want := id == "sus-other"
		if _, ok, err := s.Verify(ctx, open[id].Access); ok != want || err != nil {
			t.Errorf("%s session open = %v, want %v (%v)", id, ok, want, err)
		}
		if _, ok, err := s.Refresh(ctx, open[id].Refresh); ok != want || err != nil {
			t.Errorf("%s refreshed = %v, want %v (%v)", id, ok, want, err)
		}
		if _, err := s.Issue(ctx, id, ""); errors.Is(err, ErrSuspended) == want {
			t.Errorf("%s new session: %v", id, err)
		}
	}
	if _, _, err := s.Login(ctx, "sus-owner@example.com", "right password"); !errors.Is(err, ErrSuspended) {
		t.Errorf("sign-in of a suspended account: %v", err)
	}
	if _, ok, err := s.Login(ctx, "sus-owner@example.com", "wrong password"); ok || err != nil {
		t.Errorf("a wrong password must not reveal the suspension: %v %v", ok, err)
	}
	if same, err := s.SameAccount(ctx, "sus-kid", "sus-owner"); !same || err != nil {
		t.Errorf("a profile and its owner are one account: %v %v", same, err)
	}
	if same, _ := s.SameAccount(ctx, "sus-owner", "sus-other"); same {
		t.Error("two accounts taken for one")
	}

	if _, err := pool.Exec(ctx, "UPDATE sessions SET revoked_at = NULL WHERE user_id = 'sus-owner'"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Refresh(ctx, open["sus-owner"].Refresh); ok || err != nil {
		t.Errorf("a session left open by an older server was refreshed: %v %v", ok, err)
	}

	if found, err := s.SetSuspended(ctx, "sus-owner", false); !found || err != nil {
		t.Fatal(found, err)
	}
	if _, ok, err := s.Login(ctx, "sus-owner@example.com", "right password"); !ok || err != nil {
		t.Errorf("sign-in after the suspension: %v %v", ok, err)
	}
	if found, err := s.SetSuspended(ctx, "sus-nobody", true); found || err != nil {
		t.Errorf("unknown account: %v %v", found, err)
	}
}
