package api

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strconv"
	"time"

	"typetype.dev/server/internal/config"
	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/plugins"
	"typetype.dev/server/internal/youtube"
)

func (s *Server) startPlugins() {
	key := sha256.Sum256([]byte("typetype.plugin-media." + s.Cfg.JWTSecret))
	accountKey := sha256.Sum256([]byte("typetype.plugin-account." + s.Cfg.JWTSecret))
	cfg := s.Cfg.Plugins
	s.pluginHTTP = newPluginMediaClient(cfg.ProxyURL)
	s.plugins = plugins.NewManager(s.DB, s.Cache, s.Log, plugins.Options{
		Limits: plugins.Limits{
			MaxPages:  uint32(max(64, config.IntEnv("PLUGINS_MAX_MEMORY_MB", 64)) * 16),
			CallTime:  time.Duration(max(1, config.IntEnv("PLUGINS_CALL_TIMEOUT_SECONDS", 10))) * time.Second,
			Instances: max(1, config.IntEnv("PLUGINS_INSTANCES", 4)),
		},
		Proxy: cfg.ProxyURL, CacheDir: cfg.CacheDir, MediaKey: key[:],
		SecretKey: secretConfig("PLUGIN_SECRET_ENCRYPTION_KEY"), AccountKey: accountKey[:],
		Own: s.Cfg.Services(),
	})
	if s.DB != nil {
		s.plugins.Start(context.Background(), cfg.OfficialIndex, cfg.CommunityIndex)
	}
}

// pluginError writes a failure blamed on a plugin or on its site, never on the server: the code, who is at fault,
// the plugin, and whether a retry may help. error repeats the code for clients that only read that field.
func pluginError(w http.ResponseWriter, r *http.Request, e *plugins.Error) {
	body := map[string]any{"error": e.Code, "code": e.Code, "source": e.Source, "plugin": e.Plugin, "retryable": e.Retryable,
		"requestId": httpx.RequestID(r.Context())}
	if e.Retryable {
		w.Header().Set("Retry-After", "5")
	}
	httpx.JSON(w, e.Status(), body)
}

type serviceInfo struct {
	ID           int      `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	PluginID     string   `json:"pluginId,omitempty"`
	Version      string   `json:"version,omitempty"`
	Capabilities []string `json:"capabilities"`
	URLHosts     []string `json:"urlHosts,omitempty"`
	Icon         string   `json:"icon,omitempty"`
	Available    bool     `json:"available"`
}

var builtinServices = []serviceInfo{
	{ID: 0, Name: "YouTube", Kind: "builtin", Capabilities: []string{"search", "video", "channel", "comments", "trending"}, Available: true},
	{ID: 5, Name: "BiliBili", Kind: "builtin", Capabilities: []string{"search", "video", "channel", "comments", "trending"}, Available: true},
	{ID: 6, Name: "NicoNico", Kind: "builtin", Capabilities: []string{"search", "video", "channel", "comments", "trending"}, Available: true},
}

func (s *Server) services(w http.ResponseWriter, r *http.Request) {
	out := append([]serviceInfo{}, builtinServices...)
	for _, p := range s.plugins.Active() {
		m, st := p.Manifest(), p.Status()
		if !m.IsService() {
			continue
		}
		out = append(out, serviceInfo{ID: p.ServiceID, Name: m.Name, Kind: "plugin", PluginID: m.ID, Version: m.Version,
			Capabilities: m.Capabilities, URLHosts: p.Policy().URLs, Icon: plugins.IconPath(p.ServiceID, s.plugins.IconVersion(p.ServiceID)),
			Available: st.Breaker == plugins.CircuitClosed || st.Breaker == plugins.CircuitHalfOpen})
	}
	httpx.JSON(w, http.StatusOK, out)
}

// pluginIcon serves the icon stored with an installed plugin. The server checked it is a small square PNG when it was
// installed; nosniff keeps a browser from reading it as anything else.
func (s *Server) pluginIcon(w http.ResponseWriter, r *http.Request) {
	sid, err := strconv.Atoi(r.PathValue("serviceId"))
	if err != nil || sid < plugins.FirstServiceID {
		httpx.Error(w, r, http.StatusNotFound, "No such icon", "not_found")
		return
	}
	b, err := s.plugins.Icon(r.Context(), sid)
	if err != nil || b == nil {
		httpx.Error(w, r, http.StatusNotFound, "No such icon", "not_found")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Write(b)
}

// media turns a URL a plugin returned into a link through this server's plugin media proxy.
func (s *Server) media(p *plugins.Plugin, raw string) string {
	if raw == "" {
		return ""
	}
	return s.mediaLink(p.Manifest().ID, raw)
}

func (s *Server) pluginItem(p *plugins.Plugin, v plugins.VideoItem) youtube.VideoItem {
	it := youtube.VideoItem{ID: v.URL, Title: v.Title, URL: v.URL, ThumbnailURL: s.media(p, v.ThumbnailURL),
		UploaderName: v.UploaderName, UploaderURL: v.UploaderURL, UploaderAvatarURL: s.media(p, v.UploaderAvatarURL),
		Duration: v.DurationSeconds, ViewCount: v.ViewCount, Uploaded: -1, StreamType: "video_stream", IsLive: v.IsLive}
	if v.IsLive {
		it.StreamType = "live_stream"
	}
	if v.ShortDescription != "" {
		d := v.ShortDescription
		it.ShortDescription = &d
	}
	if v.PublishedAt > 0 {
		at := v.PublishedAt
		it.Uploaded, it.PublishedAt, it.UploadDate = at, &at, time.UnixMilli(at).UTC().Format(time.RFC3339)
	}
	return it
}

func (s *Server) pluginItems(p *plugins.Plugin, list []plugins.VideoItem) []youtube.VideoItem {
	out := make([]youtube.VideoItem, 0, len(list))
	for _, v := range list {
		out = append(out, s.pluginItem(p, v))
	}
	return out
}
