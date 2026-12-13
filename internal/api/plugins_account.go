package api

import (
	"errors"
	"net/http"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/plugins"
)

// accountPluginError answers a user's change to an account plugin. The codes are fixed for the apps to translate.
func (s *Server) accountPluginError(w http.ResponseWriter, r *http.Request, err error) {
	var bad *plugins.BadSetting
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &bad):
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "plugin_field_invalid", "code": "plugin_field_invalid",
			"field": bad.Key, "requestId": httpx.RequestID(r.Context())})
	case errors.Is(err, plugins.ErrNotForAccounts):
		httpx.Error(w, r, http.StatusNotFound, err.Error(), "plugin_not_for_accounts")
	case errors.Is(err, plugins.ErrNeedsWarning):
		httpx.Error(w, r, http.StatusConflict, err.Error(), "plugin_warning_not_acknowledged")
	case errors.Is(err, plugins.ErrNoSecretKey):
		httpx.Error(w, r, http.StatusServiceUnavailable, err.Error(), "plugin_secrets_unavailable")
	default:
		s.fail(w, r, err)
	}
}

// accountPluginRoutes let a user turn plugins on for themselves. Nothing here ever returns a secret, and no answer
// may be cached on the way.
func (s *Server) accountPluginRoutes(rt *Router) {
	own := func(h func(w http.ResponseWriter, r *http.Request, user string)) http.HandlerFunc {
		return s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
			w.Header().Set("Cache-Control", "no-store")
			if !guestRefused(w, r, user, "Guest users do not have an account") {
				h(w, r, user)
			}
		})
	}
	rt.Handle("GET", "/plugins/account", own(func(w http.ResponseWriter, r *http.Request, user string) {
		if !s.plugins.On() {
			httpx.JSON(w, http.StatusOK, []plugins.AccountPlugin{})
			return
		}
		out, err := s.plugins.Accounts(r.Context(), user)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	}))
	rt.Handle("PUT", "/plugins/account/{id}", own(func(w http.ResponseWriter, r *http.Request, user string) {
		var req plugins.AccountChange
		if decodeOr(w, r, &req, "Invalid request body") {
			s.accountPluginError(w, r, s.plugins.SetAccount(r.Context(), user, r.PathValue("id"), req))
		}
	}))
	rt.Handle("DELETE", "/plugins/account/{id}", own(func(w http.ResponseWriter, r *http.Request, user string) {
		s.accountPluginError(w, r, s.plugins.RemoveAccount(r.Context(), user, r.PathValue("id")))
	}))
}
