package plugins

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"typetype.dev/server/internal/netguard"
)

const (
	fetchTimeout      = 10 * time.Second
	maxFetchBytes     = 4 << 20
	maxRequestBody    = 256 << 10
	maxFetchesPerCall = 24
	maxRedirects      = 3
	fetchUserAgent    = "TypeType-Plugin/1"
)

var droppedHeaders = map[string]bool{"host": true, "connection": true, "content-length": true, "transfer-encoding": true,
	"te": true, "upgrade": true, "proxy-authorization": true, "proxy-connection": true, "keep-alive": true, "trailer": true}

// fetcher is the only network access a plugin has: approved hosts, public addresses, bounded size and time.
type fetcher struct {
	client  *http.Client
	proxied bool
}

func newFetcher(proxy string) *fetcher {
	t := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, Control: netguard.PublicOnly}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: fetchTimeout,
	}
	f := &fetcher{}
	if u, err := url.Parse(proxy); err == nil && proxy != "" {
		t.Proxy = http.ProxyURL(u)
		t.DialContext = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
		f.proxied = true
	}
	f.client = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return f
}

type fetchFail struct{ code, detail string }

func (e *fetchFail) Error() string { return e.code + ": " + e.detail }

func (f *fetcher) check(ctx context.Context, p Policy, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, &fetchFail{"bad_url", "malformed URL"}
	case u.Scheme != "https":
		return nil, &fetchFail{"bad_url", "https required: " + u.Scheme}
	case u.User != nil:
		return nil, &fetchFail{"bad_url", "credentials in URL"}
	case u.Port() != "" && u.Port() != "443":
		return nil, &fetchFail{"bad_url", "port " + u.Port() + " not allowed"}
	case !p.AllowsFetch(u.Hostname()):
		return nil, &fetchFail{"forbidden_host", u.Hostname() + " is not in network.fetch"}
	}
	if f.proxied {
		if err := netguard.CheckHost(ctx, u.Hostname()); err != nil {
			return nil, &fetchFail{"private_address", u.Hostname() + ": " + err.Error()}
		}
	}
	return u, nil
}

// do runs one plugin request, following up to maxRedirects redirects, each checked against the policy.
func (f *fetcher) do(ctx context.Context, p Policy, req FetchRequest) FetchResponse {
	return f.send(ctx, p, req, false)
}

// requestMethod is the method of req. PUT, PATCH and DELETE only pass for a plugin that runs for a user who turned it
// on (writes), since a service plugin only reads public data.
func requestMethod(req FetchRequest, writes bool) (string, error) {
	method := strings.ToUpper(req.Method)
	switch method {
	case "":
		return http.MethodGet, nil
	case http.MethodGet, http.MethodPost, http.MethodHead:
		return method, nil
	case http.MethodPut, http.MethodPatch, http.MethodDelete:
		if writes {
			return method, nil
		}
		return "", &fetchFail{"bad_request", "method " + method + " only works while the plugin runs for a user"}
	}
	return "", &fetchFail{"bad_request", "method " + method + " not allowed"}
}

// send is do with writes, for a plugin that runs for a user.
func (f *fetcher) send(ctx context.Context, p Policy, req FetchRequest, writes bool) FetchResponse {
	method, err := requestMethod(req, writes)
	if err != nil {
		return failure(err)
	}
	if len(req.Form) > 0 {
		return failed("bad_request", "form only works for a local address")
	}
	sent, err := requestBody(req, maxRequestBody)
	if err != nil {
		return failure(err)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTime(req))
	defer cancel()
	target := req.URL
	for hop := 0; ; hop++ {
		u, err := f.check(ctx, p, target)
		if err != nil {
			return failure(err)
		}
		var body io.Reader
		if len(sent) > 0 && method != http.MethodGet && method != http.MethodHead {
			body = bytes.NewReader(sent)
		}
		hr, _ := http.NewRequestWithContext(ctx, method, u.String(), body)
		setHeaders(hr, req.Headers)
		res, err := f.client.Do(hr)
		if err != nil {
			return failure(err)
		}
		if loc := res.Header.Get("Location"); res.StatusCode >= 300 && res.StatusCode < 400 && loc != "" {
			res.Body.Close()
			if hop >= maxRedirects {
				return failed("too_many_redirects", "more than 3 redirects")
			}
			next, err := u.Parse(loc)
			if err != nil {
				return failed("bad_url", "malformed redirect")
			}
			target = next.String()
			if res.StatusCode == http.StatusSeeOther || method == http.MethodPost && res.StatusCode != http.StatusTemporaryRedirect && res.StatusCode != http.StatusPermanentRedirect {
				method = http.MethodGet
			}
			continue
		}
		return read(res, u.String())
	}
}

func read(res *http.Response, final string) FetchResponse {
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxFetchBytes+1))
	if err != nil {
		return failure(err)
	}
	if len(b) > maxFetchBytes {
		return failed("too_large", fmt.Sprintf("response over %d bytes", maxFetchBytes))
	}
	h := make(map[string]string, len(res.Header))
	for k, v := range res.Header {
		h[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	return FetchResponse{Status: res.StatusCode, URL: final, Headers: h, Body: string(b)}
}

func failure(err error) FetchResponse {
	var ff *fetchFail
	switch {
	case errors.As(err, &ff):
		return failed(ff.code, ff.detail)
	case errors.Is(err, errNotLocal):
		return failed("refused_address", errNotLocal.Error())
	case errors.Is(err, netguard.ErrNonPublic):
		return failed("private_address", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return failed("timeout", "no answer in time")
	}
	return failed("network", err.Error())
}

func failed(code, detail string) FetchResponse {
	return FetchResponse{Error: &PluginReport{Code: code, Detail: detail}}
}
