package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Config reads the same environment variables as the Kotlin server, with the same defaults, so an existing
// deployment switches binaries without touching its compose file.
type Config struct {
	Port             string
	DatabaseURL      string
	DatabaseUser     string
	DatabasePassword string
	DragonflyURL     string
	JWTSecret        string
	AllowedOrigins   map[string]bool
	AllowAnyOrigin   bool
	InstanceID       string
	PushEnabled      bool
	SubtitleService  string
	DownloaderURL    string
	YoutubeProxyURL  string
	YoutubeFallback  string
	YoutubeTokenURL  string
	YoutubeChecks    bool
	Plugins          Plugins
}

// Plugins says where the server finds plugin indexes and keeps compiled plugins.
type Plugins struct {
	OfficialIndex  string
	CommunityIndex string
	CacheDir       string
	ProxyURL       string
}

const (
	officialPluginIndex  = "https://raw.githubusercontent.com/TypeType-Video/TypeType-Plugins/main/index/official.json"
	communityPluginIndex = "https://raw.githubusercontent.com/TypeType-Video/TypeType-Plugins/main/index/community.json"
)

func Load() (*Config, error) {
	c := &Config{
		Port:             env("PORT", "8080"),
		DatabaseURL:      env("DATABASE_URL", "jdbc:postgresql://localhost:5432/typetype"),
		DatabaseUser:     env("DATABASE_USER", "typetype"),
		DatabasePassword: env("DATABASE_PASSWORD", "typetype"),
		DragonflyURL:     env("DRAGONFLY_URL", "redis://localhost:6379"),
		JWTSecret:        os.Getenv("JWT_SECRET"),
		InstanceID:       strings.TrimSpace(os.Getenv("TYPE_TYPE_INSTANCE_ID")),
		PushEnabled:      boolEnv("TYPE_TYPE_PUSH_NOTIFICATIONS_ENABLED", true),
		SubtitleService:  env("SUBTITLE_SERVICE_URL", "http://typetype-token:8081"),
		DownloaderURL:    env("DOWNLOADER_SERVICE_URL", "http://typetype-downloader:18093"),
		YoutubeProxyURL:  os.Getenv("YOUTUBE_OUTBOUND_PROXY_URL"),
		YoutubeFallback:  strings.TrimSpace(os.Getenv("YOUTUBE_COMMENTS_FALLBACK_PROXY_URL")),
		YoutubeTokenURL:  os.Getenv("YOUTUBE_TOKEN_SERVICE_URL"),
		YoutubeChecks:    boolEnv("YOUTUBE_HEALTH_CHECK_ENABLED", true),
		Plugins: Plugins{
			OfficialIndex:  env("PLUGINS_OFFICIAL_INDEX_URL", officialPluginIndex),
			CommunityIndex: env("PLUGINS_COMMUNITY_INDEX_URL", communityPluginIndex),
			CacheDir:       env("PLUGINS_CACHE_DIR", filepath.Join(os.TempDir(), "typetype-plugins")),
			ProxyURL:       os.Getenv("PLUGINS_OUTBOUND_PROXY_URL"),
		},
	}
	if c.InstanceID == "" {
		c.InstanceID = "typetype"
	}
	// The YouTube account login (device code, TV token) lives in the token service, like the Kotlin server's
	// TypetypeTokenYoutubeSessionClient on SUBTITLE_SERVICE_URL: without its own URL it is that one.
	if strings.TrimSpace(c.YoutubeTokenURL) == "" {
		c.YoutubeTokenURL = c.SubtitleService
	}
	c.AllowedOrigins = map[string]bool{}
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			c.AllowedOrigins[o] = true
		}
	}
	if len(c.AllowedOrigins) == 0 {
		return nil, errors.New("ALLOWED_ORIGINS environment variable must be set")
	}
	c.AllowAnyOrigin = c.AllowedOrigins["*"]
	return c, nil
}

// Services lists the URLs of everything this server talks to inside its own network.
func (c *Config) Services() []string {
	out := []string{c.DatabaseURL, c.DragonflyURL, c.SubtitleService, c.DownloaderURL, c.YoutubeProxyURL, c.YoutubeFallback,
		c.YoutubeTokenURL, c.Plugins.ProxyURL}
	for _, name := range []string{"RECOMMENDER_SERVICE_URL", "TWITCH_SERVICE_URL", "YOUTUBE_EGRESS_GLUETUN_URL", "OIDC_DISCOVERY_URL"} {
		out = append(out, strings.TrimSpace(os.Getenv(name)))
	}
	return slices.DeleteFunc(out, func(s string) bool { return s == "" })
}

// PostgresDSN turns the JDBC URL the Kotlin server takes into a libpq URL, keeping the separate user and password.
func (c *Config) PostgresDSN() (string, error) {
	raw := strings.TrimPrefix(c.DatabaseURL, "jdbc:")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") {
		return "", fmt.Errorf("DATABASE_URL is not a postgresql URL: %q", c.DatabaseURL)
	}
	q := u.Query()
	if user := q.Get("user"); user != "" {
		c.DatabaseUser = user
		q.Del("user")
	}
	if pw := q.Get("password"); pw != "" {
		c.DatabasePassword = pw
		q.Del("password")
	}
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "disable")
	}
	u.RawQuery = q.Encode()
	u.User = url.UserPassword(c.DatabaseUser, c.DatabasePassword)
	return u.String(), nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func boolEnv(key string, def bool) bool {
	switch os.Getenv(key) {
	case "true":
		return true
	case "false":
		return false
	}
	return def
}

func IntEnv(key string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return def
	}
	return v
}
