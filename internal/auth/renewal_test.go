package auth

import (
	"context"
	"testing"
	"time"
)

func TestARenewalWhoseAnswerWasLostCanBeAskedAgain(t *testing.T) {
	s, ctx := renewalService(t)
	first := signIn(t, s)
	lost, ok, err := s.Refresh(ctx, first.Refresh)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	again, ok, err := s.Refresh(ctx, first.Refresh)
	if !ok || err != nil {
		t.Fatal("the old token was refused", err)
	}
	if again.Refresh != lost.Refresh || again.Refresh == first.Refresh {
		t.Fatal("asking twice must give the same new token")
	}
	for _, access := range []string{lost.Access, again.Access} {
		if _, ok, _ := s.Verify(ctx, access); !ok {
			t.Fatal("an access token of the renewal is refused")
		}
	}
	if _, ok, _ := s.Refresh(ctx, again.Refresh); !ok {
		t.Fatal("the new token is refused")
	}
	if _, ok, _ := s.Refresh(ctx, first.Refresh); ok {
		t.Fatal("a token two renewals old still works")
	}
}

func TestTheOldTokenStopsOnceTheNewOneIsUsed(t *testing.T) {
	s, ctx := renewalService(t)
	first := signIn(t, s)
	next, _, _ := s.Refresh(ctx, first.Refresh)
	id := sessionOf(t, s, next)
	age(t, s, id, 2*time.Minute)

	before := Sign(s.secret, Claims{ID: UUID(), Subject: renewalUser, SessionID: id, Expires: time.Now().Add(accessTTL - 10*time.Minute).Unix()})
	if _, ok, _ := s.Verify(ctx, before); !ok {
		t.Fatal("an access token older than the renewal is refused")
	}
	if !renews(t, s, first.Refresh) {
		t.Fatal("using an older access token says nothing about the new one, the old one must stay")
	}
	if _, ok, _ := s.Verify(ctx, next.Access); !ok {
		t.Fatal("the new access token is refused")
	}
	if renews(t, s, first.Refresh) {
		t.Fatal("the client holds the new token, the old one must stop")
	}
	if _, ok, _ := s.Refresh(ctx, next.Refresh); !ok {
		t.Fatal("the new token is refused")
	}
}

func TestTheOldTokenStaysAMinuteAfterTheNewOneIsUsed(t *testing.T) {
	s, ctx := renewalService(t)
	first := signIn(t, s)
	next, _, _ := s.Refresh(ctx, first.Refresh)
	if _, ok, _ := s.Verify(ctx, next.Access); !ok {
		t.Fatal("the new access token is refused")
	}
	if !renews(t, s, first.Refresh) {
		t.Fatal("an app killed before it wrote the new token down is signed out")
	}
}

func TestSigningOutWithTheOldTokenEndsTheSession(t *testing.T) {
	s, ctx := renewalService(t)
	first := signIn(t, s)
	next, _, _ := s.Refresh(ctx, first.Refresh)
	if err := s.Logout(ctx, first.Refresh); err != nil {
		t.Fatal(err)
	}
	for _, refresh := range []string{first.Refresh, next.Refresh} {
		if _, ok, _ := s.Refresh(ctx, refresh); ok {
			t.Fatal("a signed-out session was renewed")
		}
	}
	if _, ok, _ := s.Verify(ctx, next.Access); ok {
		t.Fatal("a signed-out session still answers")
	}
}

const renewalUser = "renewal-user"

func renewalService(t *testing.T) (*Service, context.Context) {
	pool, ctx := testPool(t), context.Background()
	clean := func() { pool.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1", renewalUser) }
	clean()
	t.Cleanup(clean)
	return NewService(pool, "secret", SessionConfig{RefreshTTL: guestTTL}), ctx
}

func signIn(t *testing.T, s *Service) Tokens {
	t.Helper()
	tokens, err := s.Issue(context.Background(), renewalUser)
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func sessionOf(t *testing.T, s *Service, tokens Tokens) string {
	t.Helper()
	c, ok := s.claims(tokens.Access, time.Now())
	if !ok {
		t.Fatal("unreadable access token")
	}
	return c.SessionID
}

// age moves a renewal back in time.
func age(t *testing.T, s *Service, id string, by time.Duration) {
	t.Helper()
	if _, err := s.db.Exec(context.Background(), "UPDATE sessions SET refreshed_at = refreshed_at - $2 WHERE id = $1", id, by.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	s.forget(id)
}

// renews tells whether a refresh token is still accepted, without using it.
func renews(t *testing.T, s *Service, refresh string) bool {
	t.Helper()
	var known bool
	if err := s.db.QueryRow(context.Background(),
		"SELECT EXISTS (SELECT 1 FROM sessions WHERE refresh_token_hash = $1 OR previous_refresh_token_hash = $1)", refreshHash(refresh)).Scan(&known); err != nil {
		t.Fatal(err)
	}
	return known
}
