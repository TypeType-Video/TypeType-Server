package api

import (
	"encoding/base64"
	"errors"
	"net/http"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/plugins"
)

const maxPluginUpload = 48 << 20

type approveBody struct {
	Approve *plugins.Policy `json:"approve"`
}

// pluginAdminError tells the admin exactly what went wrong; only admins ever see these details.
func pluginAdminError(w http.ResponseWriter, r *http.Request, err error) {
	var approval *plugins.ApprovalError
	var taken *plugins.HostTakenError
	switch {
	case err == nil:
		httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.As(err, &approval):
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "plugin_approval_required", "code": "plugin_approval_required",
			"policy": approval.Policy, "requestId": httpx.RequestID(r.Context())})
	case errors.As(err, &taken):
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "plugin_host_taken", "host": taken.Host,
			"plugin": taken.Plugin, "requestId": httpx.RequestID(r.Context())})
	case errors.Is(err, plugins.ErrOff):
		httpx.Error(w, r, http.StatusConflict, err.Error(), "plugins_off")
	case errors.Is(err, plugins.ErrNotFound):
		httpx.Error(w, r, http.StatusNotFound, err.Error(), "plugin_not_installed")
	case errors.Is(err, plugins.ErrNeedsAcknowledge):
		httpx.Error(w, r, http.StatusBadRequest, err.Error(), "community_warning_not_acknowledged")
	case errors.Is(err, plugins.ErrNoPrevious):
		httpx.Error(w, r, http.StatusConflict, err.Error(), "plugin_no_previous_version")
	default:
		httpx.Error(w, r, http.StatusUnprocessableEntity, err.Error(), "plugin_change_failed")
	}
}

func (s *Server) pluginAdminRoutes(rt *Router) {
	admin := func(h func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return s.adminOnly(func(w http.ResponseWriter, r *http.Request, _ string) { h(w, r) })
	}
	rt.Handle("GET", "/admin/plugins/system", admin(func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]bool{"enabled": s.plugins.On()})
	}))
	rt.Handle("PUT", "/admin/plugins/system", admin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if decodeOr(w, r, &req, "Invalid request body") {
			pluginAdminError(w, r, s.plugins.SetOn(r.Context(), req.Enabled))
		}
	}))
	rt.Handle("GET", "/admin/plugins", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := s.plugins.Installed(r.Context())
		if err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, "Could not read plugins", "error")
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	}))
	rt.Handle("GET", "/admin/plugins/catalog", admin(func(w http.ResponseWriter, r *http.Request) {
		entries, problems, err := s.plugins.Catalog(r.Context(), r.URL.Query().Get("q"))
		if errors.Is(err, plugins.ErrOff) {
			pluginAdminError(w, r, err)
			return
		}
		if err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, "Could not read plugin sources", "error")
			return
		}
		if problems == nil {
			problems = []plugins.SourceProblem{}
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"entries": entries, "problems": problems})
	}))
	rt.Handle("GET", "/admin/plugins/sources", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := s.plugins.Sources(r.Context())
		if err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, "Could not read plugin sources", "error")
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	}))
	rt.Handle("PUT", "/admin/plugins/sources", admin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL         string `json:"url"`
			Enabled     bool   `json:"enabled"`
			Acknowledge bool   `json:"acknowledgeWarning"`
		}
		if decodeOr(w, r, &req, "Invalid request body") {
			pluginAdminError(w, r, s.plugins.SetSource(r.Context(), req.URL, req.Enabled, req.Acknowledge))
		}
	}))
	rt.Handle("POST", "/admin/plugins/install", admin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID      string          `json:"id"`
			Approve *plugins.Policy `json:"approve"`
		}
		if decodeOr(w, r, &req, "Invalid request body") {
			pluginAdminError(w, r, s.plugins.Install(r.Context(), req.ID, req.Approve))
		}
	}))
	rt.Handle("POST", "/admin/plugins/upload", admin(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxPluginUpload)
		var req struct {
			Wasm    string          `json:"wasm"`
			Approve *plugins.Policy `json:"approve"`
		}
		if !decodeOr(w, r, &req, "Invalid request body") {
			return
		}
		wasm, err := base64.StdEncoding.DecodeString(req.Wasm)
		if err != nil {
			httpx.Error(w, r, http.StatusBadRequest, "wasm must be base64", "bad_request")
			return
		}
		id, err := s.plugins.InstallLocal(r.Context(), wasm, req.Approve)
		if err != nil {
			pluginAdminError(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"id": id})
	}))
	rt.Handle("POST", "/admin/plugins/{id}/update", admin(func(w http.ResponseWriter, r *http.Request) {
		var req approveBody
		if decodeOr(w, r, &req, "Invalid request body") {
			pluginAdminError(w, r, s.plugins.Update(r.Context(), r.PathValue("id"), req.Approve))
		}
	}))
	rt.Handle("POST", "/admin/plugins/{id}/rollback", admin(func(w http.ResponseWriter, r *http.Request) {
		pluginAdminError(w, r, s.plugins.Rollback(r.Context(), r.PathValue("id")))
	}))
	rt.Handle("POST", "/admin/plugins/{id}/enable", admin(func(w http.ResponseWriter, r *http.Request) {
		pluginAdminError(w, r, s.plugins.SetEnabled(r.Context(), r.PathValue("id"), true))
	}))
	rt.Handle("POST", "/admin/plugins/{id}/disable", admin(func(w http.ResponseWriter, r *http.Request) {
		pluginAdminError(w, r, s.plugins.SetEnabled(r.Context(), r.PathValue("id"), false))
	}))
	rt.Handle("PUT", "/admin/plugins/{id}/settings", admin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Settings map[string]any  `json:"settings"`
			Approve  *plugins.Policy `json:"approve"`
		}
		if decodeOr(w, r, &req, "Invalid request body") {
			pluginAdminError(w, r, s.plugins.SetSettings(r.Context(), r.PathValue("id"), req.Settings, req.Approve))
		}
	}))
	rt.Handle("PUT", "/admin/plugins/{id}/permissions", admin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Denied []string `json:"denied"`
		}
		if decodeOr(w, r, &req, "Invalid request body") {
			pluginAdminError(w, r, s.plugins.SetDenied(r.Context(), r.PathValue("id"), req.Denied))
		}
	}))
	rt.Handle("DELETE", "/admin/plugins/{id}", admin(func(w http.ResponseWriter, r *http.Request) {
		pluginAdminError(w, r, s.plugins.Uninstall(r.Context(), r.PathValue("id")))
	}))
}
