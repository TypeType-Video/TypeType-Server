package config

import (
	"slices"
	"testing"
)

func TestYoutubeLoginUsesTheTokenServiceByDefault(t *testing.T) {
	t.Setenv("ALLOWED_ORIGINS", "https://example.test")
	t.Setenv("SUBTITLE_SERVICE_URL", "http://token:8081")
	t.Setenv("YOUTUBE_TOKEN_SERVICE_URL", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.YoutubeTokenURL != "http://token:8081" {
		t.Fatalf("login goes to %q", c.YoutubeTokenURL)
	}
	t.Setenv("YOUTUBE_TOKEN_SERVICE_URL", "http://other:9000")
	if c, _ = Load(); c.YoutubeTokenURL != "http://other:9000" {
		t.Fatalf("explicit URL ignored: %q", c.YoutubeTokenURL)
	}
}

func TestServicesAreTheAddressesPluginsNeverReach(t *testing.T) {
	t.Setenv("ALLOWED_ORIGINS", "https://example.test")
	t.Setenv("DRAGONFLY_URL", "redis://cache:6379")
	t.Setenv("RECOMMENDER_SERVICE_URL", "http://recommender:8090")
	t.Setenv("PLUGINS_OUTBOUND_PROXY_URL", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got := c.Services()
	for _, want := range []string{c.DatabaseURL, "redis://cache:6379", "http://recommender:8090", c.SubtitleService} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is missing from %v", want, got)
		}
	}
	if slices.Contains(got, "") {
		t.Error("an unset service is listed")
	}
}
