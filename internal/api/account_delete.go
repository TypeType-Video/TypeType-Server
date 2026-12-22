package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"typetype.dev/server/internal/auth"
)

func (s *Server) accountDeleteRoutes(rt *Router) {
	rt.Handle("DELETE", "/account", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		if guestRefused(w, r, user, "Guest users have no account to delete") {
			return
		}
		var req struct {
			CurrentPassword *string `json:"currentPassword"`
			Email           *string `json:"email"`
		}
		if !decodeOr(w, r, &req, "Invalid request body") {
			return
		}
		owner := s.identityUser(r.Context(), user)
		var hash, email string
		var issuer *string
		err := s.DB.QueryRow(r.Context(), "SELECT password_hash, email, oidc_issuer FROM users WHERE id = $1", owner).Scan(&hash, &email, &issuer)
		if isNoRows(err) {
			plain(w, r, http.StatusNotFound, "User not found")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// An account managed by an identity provider has no password here: typing its email confirms instead.
		confirmed := req.CurrentPassword != nil && issuer == nil && auth.CheckPassword(r.Context(), *req.CurrentPassword, hash)
		if issuer != nil && req.Email != nil && strings.EqualFold(strings.TrimSpace(*req.Email), email) {
			confirmed = true
		}
		if !confirmed {
			plain(w, r, http.StatusForbidden, "CONFIRMATION_INVALID")
			return
		}
		if s.deleteAccount(w, r, owner) {
			s.setRefreshCookie(w, "", true)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	rt.Handle("DELETE", "/admin/users/{id}", s.adminOnly(func(w http.ResponseWriter, r *http.Request, _ string) {
		if s.deleteAccount(w, r, s.identityUser(r.Context(), r.PathValue("id"))) {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}

// deleteAccount revokes linked Twitch tokens at Twitch, removes the account with its profiles, then drops what the
// server still holds in memory for them: cached sessions, active sessions and presence.
func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request, owner string) bool {
	s.revokeTwitchTokens(r.Context(), owner)
	gone, err := s.Auth.Profiles.DeleteAccount(r.Context(), owner)
	switch {
	case errors.Is(err, auth.ErrAccountNotFound):
		plain(w, r, http.StatusNotFound, "User not found")
		return false
	case errors.Is(err, auth.ErrLastAdmin):
		plain(w, r, http.StatusConflict, "LAST_ADMIN")
		return false
	case err != nil:
		s.fail(w, r, err)
		return false
	}
	s.Auth.Forget(gone.SessionIDs...)
	s.activity.forget(gone.UserIDs)
	s.plugins.ForgetUsers(gone.UserIDs)
	s.forgetHomes(r.Context(), gone.UserIDs...)
	return true
}

func (s *Server) revokeTwitchTokens(ctx context.Context, owner string) {
	if s.twitch == nil {
		return
	}
	rows, err := s.DB.Query(ctx, "SELECT user_id FROM twitch_accounts WHERE user_id = $1 OR user_id IN "+
		"(SELECT profile_id FROM profile_accounts WHERE owner_user_id = $1)", owner)
	if err != nil {
		return
	}
	var users []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			users = append(users, u)
		}
	}
	rows.Close()
	for _, u := range users {
		if a, err := s.twitchAccount(ctx, u); err == nil {
			b, _ := json.Marshal(map[string]string{"token": a.AccessToken})
			s.twitch.do(ctx, "POST", "/v1/auth/revoke", nil, b, "")
		}
	}
}

func (a *activity) forget(users []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, u := range users {
		delete(a.presence, u)
		for k, v := range a.sessions {
			if v.UserID == u {
				delete(a.sessions, k)
			}
		}
	}
}
