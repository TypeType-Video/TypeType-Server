package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"typetype.dev/server/internal/netguard"
)

const maxLocalBody = 2 << 20

var errNotLocal = errors.New("only another machine or container of this network can be reached, never the server itself, its own services or a public address")

// cloudMetadata are the addresses cloud hosts answer with credentials on, outside the link-local range.
var cloudMetadata = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200")}

// newLocalClient reaches the addresses an admin typed in. What a name resolves to is checked when the connection
// opens, so a name that changes its mind opens nothing. own are the URLs of the services TypeType itself uses.
func newLocalClient(own []string) *http.Client {
	d := &net.Dialer{Timeout: 3 * time.Second, ControlContext: func(ctx context.Context, _, address string, _ syscall.RawConn) error {
		return checkLocal(ctx, address, own)
	}}
	return &http.Client{
		Transport:     &http.Transport{DialContext: d.DialContext, MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func checkLocal(ctx context.Context, address string, own []string) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := at.Addr().Unmap().WithZone("")
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || netguard.Public(net.IP(ip.AsSlice())) {
		return errNotLocal
	}
	for _, m := range cloudMetadata {
		if ip == m {
			return errNotLocal
		}
	}
	mine, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	for _, a := range mine {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == ip {
			return errNotLocal
		}
	}
	for _, raw := range own {
		host, port := serviceAddress(raw)
		if port != at.Port() {
			continue
		}
		found, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			continue
		}
		for _, f := range found {
			if f.Unmap().WithZone("") == ip {
				return errNotLocal
			}
		}
	}
	return nil
}

func serviceAddress(raw string) (string, uint16) {
	u, err := url.Parse(strings.TrimPrefix(raw, "jdbc:"))
	if err != nil || u.Hostname() == "" {
		return "", 0
	}
	port, err := net.LookupPort("tcp", u.Port())
	if u.Port() == "" || err != nil {
		port = map[string]int{"https": 443, "postgresql": 5432, "postgres": 5432, "redis": 6379}[u.Scheme]
		if port == 0 {
			port = 80
		}
	}
	return u.Hostname(), uint16(port)
}

// fetchLocal sends one request to an address the admin approved. It never follows a redirect: the address is exact.
func fetchLocal(ctx context.Context, c *http.Client, p Policy, req FetchRequest, sound []byte) FetchResponse {
	u, err := url.Parse(req.URL)
	if err != nil || u.User != nil {
		return failed("bad_url", "malformed URL")
	}
	if !p.AllowsLocal(u.Host) {
		return failed("forbidden_host", u.Host+" is not an address the admin approved for network.local")
	}
	method, err := requestMethod(req, true)
	if err != nil {
		return failure(err)
	}
	raw, err := requestBody(req, maxLocalBody)
	if err != nil {
		return failure(err)
	}
	body, size, mime := io.Reader(bytes.NewReader(raw)), int64(len(raw)), ""
	if len(req.Form) > 0 {
		if body, size, mime, err = formBody(req.Form, sound); err != nil {
			return failure(err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, requestTime(req))
	defer cancel()
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return failed("bad_url", "malformed URL")
	}
	hr.ContentLength = size
	setHeaders(hr, req.Headers)
	if mime != "" {
		hr.Header.Set("Content-Type", mime)
	}
	res, err := c.Do(hr)
	if err != nil {
		return failure(err)
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		res.Body.Close()
		return failed("redirect", "a local address may not redirect")
	}
	return read(res, u.String())
}

// requestBody is the body of req as bytes, whichever way the plugin wrote it.
func requestBody(req FetchRequest, limit int) ([]byte, error) {
	body := []byte(req.Body)
	if len(req.Form) > 0 && (req.Body != "" || req.BodyBase64 != "") {
		return nil, &fetchFail{"bad_request", "form comes with another body"}
	}
	if req.BodyBase64 != "" {
		b, err := base64.StdEncoding.DecodeString(req.BodyBase64)
		if err != nil || req.Body != "" {
			return nil, &fetchFail{"bad_request", "bodyBase64 is not base64, or comes with body"}
		}
		body = b
	}
	if len(body) > limit {
		return nil, &fetchFail{"bad_request", "request body too large"}
	}
	return body, nil
}

func requestTime(req FetchRequest) time.Duration {
	if t := time.Duration(req.TimeoutMs) * time.Millisecond; t > 0 && t < fetchTimeout {
		return t
	}
	return fetchTimeout
}

func setHeaders(hr *http.Request, headers map[string]string) {
	hr.Header.Set("User-Agent", fetchUserAgent)
	for k, v := range headers {
		if !droppedHeaders[strings.ToLower(k)] {
			hr.Header.Set(k, v)
		}
	}
}
