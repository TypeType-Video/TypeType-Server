package api

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"typetype.dev/server/internal/netguard"
)

// googlevideoEgress sends googlevideo requests through the YouTube proxy: their URLs carry the IP that asked for
// them, so a live segment fetched from another IP is refused.
type googlevideoEgress struct{ direct, youtube http.RoundTripper }

func withYoutubeEgress(direct http.RoundTripper, youtubeProxy string) http.RoundTripper {
	u, err := url.Parse(youtubeProxy)
	if youtubeProxy == "" || err != nil || u.Host == "" {
		return direct
	}
	return googlevideoEgress{direct: direct, youtube: &http.Transport{
		Proxy:                 http.ProxyURL(u),
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		HTTP2:                 netguard.Liveness(),
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}}
}

func (e googlevideoEgress) RoundTrip(r *http.Request) (*http.Response, error) {
	if hostIs(strings.ToLower(r.URL.Hostname()), "googlevideo.com") {
		return e.youtube.RoundTrip(r)
	}
	return e.direct.RoundTrip(r)
}
