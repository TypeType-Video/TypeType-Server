package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"typetype.dev/server/internal/netguard"
)

// webVersion is the WEB version until the embed page names the current one. YouTube turns the anonymous WEB player
// away as a bot once its version is a few weeks old, or when the agent is a Linux browser, and the player answer
// then loses the end screen.
const webVersion = "2.20261216.00.00"

type ClientInfo struct {
	Name, Version, UA string
	ID                int
	Extra             map[string]any
}

var (
	Web = ClientInfo{Name: "WEB", Version: webVersion, ID: 1,
		UA: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"}
)

// Client calls innertube with one warm connection pool and a visitor id shared by every call, refreshed hourly.
type Client struct {
	http *http.Client
	mu   sync.Mutex
	vis  string
	ver  string
	at   time.Time
	// fetching lets one caller download the embed page while the others wait for its answer; failedAt keeps
	// them from queueing one 20 s timeout each when YouTube does not answer.
	fetching sync.Mutex
	failedAt time.Time
	sig      signature
	// commentTokens keeps the comments continuation of each video page fetched, so the comments that open right
	// after the page skip a second /next.
	commentTokens sync.Map
	refused       atomic.Pointer[func()]
	answered      atomic.Pointer[func(late bool)]
	cut           atomic.Pointer[func(context.Context)]
	// fallback is the second exit of /next and /search; the held times say when the egress gets its next chance at
	// each, in Unix ms.
	fallback             *http.Client
	nextHeld, searchHeld atomic.Int64
}

// OnRefused is OkHttpDownloader.onProviderRefusal: told of every 429 YouTube answers.
func (c *Client) OnRefused(f func()) { c.refused.Store(&f) }

// OnAnswered is told how every call ended: late when YouTube gave no whole answer in time.
func (c *Client) OnAnswered(f func(late bool)) { c.answered.Store(&f) }

// OnCut is called before a call the network cut is sent again, so it can wait for the egress to be back.
func (c *Client) OnCut(f func(context.Context)) { c.cut.Store(&f) }

// noteAnswer leaves out the calls their own viewer gave up on.
func (c *Client) noteAnswer(err error) {
	f := c.answered.Load()
	if f == nil || errors.Is(err, context.Canceled) {
		return
	}
	var timeout net.Error
	(*f)(errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout())
}

func (c *Client) noteStatus(code int) {
	if f := c.refused.Load(); code == http.StatusTooManyRequests && f != nil {
		(*f)()
	}
}

type tokenAt struct {
	token string
	at    time.Time
}

func (c *Client) rememberComments(videoID, token string) {
	if token != "" {
		c.commentTokens.Store(videoID, tokenAt{token, time.Now()})
	}
}

func (c *Client) knownComments(videoID string) string {
	v, ok := c.commentTokens.Load(videoID)
	if !ok {
		return ""
	}
	t := v.(tokenAt)
	if time.Since(t.at) > 30*time.Minute {
		c.commentTokens.Delete(videoID)
		return ""
	}
	return t.token
}

func NewClient(proxy string) *Client { return &Client{http: newHTTP(proxy)} }

func newHTTP(proxy string) *http.Client {
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:   true,
		HTTP2:               netguard.Liveness(),
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     120 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if proxy != "" {
		if u, err := url.Parse(proxy); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	tr.DisableCompression = true
	return &http.Client{Transport: inflating{tr}, Timeout: 20 * time.Second}
}

// NewClientWithHTTP is a client that sends every YouTube call through hc, for tests that stand a fake YouTube in.
func NewClientWithHTTP(hc *http.Client) *Client {
	return &Client{http: hc}
}

var (
	visitorRe    = regexp.MustCompile(`"VISITOR_DATA":"([^"]+)"`)
	webVersionRe = regexp.MustCompile(`"INNERTUBE_CLIENT_VERSION":"(2\.[0-9.]+)"`)
)

// Visitor returns a visitor id from the embed page, kept for an hour.
func (c *Client) Visitor(ctx context.Context) string {
	if v := c.cachedVisitor(); v != "" {
		return v
	}
	c.fetching.Lock()
	defer c.fetching.Unlock()
	if v := c.cachedVisitor(); v != "" {
		return v
	}
	c.mu.Lock()
	failed := time.Since(c.failedAt) < 10*time.Second
	c.mu.Unlock()
	if failed {
		return ""
	}
	v, ver := c.fetchVisitor(ctx)
	c.mu.Lock()
	if v == "" {
		c.failedAt = time.Now()
	} else {
		c.vis, c.at = v, time.Now()
	}
	if ver != "" {
		c.ver = ver
	}
	c.mu.Unlock()
	return v
}

func (c *Client) cachedVisitor() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.vis != "" && time.Since(c.at) < time.Hour {
		return c.vis
	}
	return ""
}

// WebVersion is the WEB version the last embed page named.
func (c *Client) WebVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ver != "" {
		return c.ver
	}
	return webVersion
}

func (c *Client) fetchVisitor(ctx context.Context) (string, string) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://www.youtube.com/embed/aqz-KE-bpKQ", nil)
	req.Header.Set("User-Agent", Web.UA)
	res, err := c.http.Do(req)
	if err != nil {
		return "", ""
	}
	defer res.Body.Close()
	c.noteStatus(res.StatusCode)
	return scanVisitor(io.LimitReader(res.Body, 4<<20))
}

// scanVisitor stops reading at the visitor id, a quarter into the 150 KB embed page; the WEB version comes before it.
func scanVisitor(r io.Reader) (string, string) {
	buf := make([]byte, 0, 64<<10)
	for {
		if len(buf) == cap(buf) {
			buf = slices.Grow(buf, cap(buf))
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if m := visitorRe.FindSubmatch(buf); m != nil {
			ver := ""
			if v := webVersionRe.FindSubmatch(buf); v != nil {
				ver = string(v[1])
			}
			return string(m[1]), ver
		}
		if err != nil {
			return "", ""
		}
	}
}

var ErrStatus = errors.New("innertube status")

// ErrCut is a call the network lost twice, as when the egress moves: YouTube refused nothing.
var ErrCut = errors.New("connection to YouTube lost")

// contentLanguage is the interface language of the metadata requests. YouTube machine-translates video titles into
// the language a request names, and it has no translations into Zulu, so "zu" keeps every title, description and
// chapter as the uploader wrote it, as PipePipe's YoutubeService does. The texts YouTube writes itself come back in
// Zulu then ("ezinsukwini ezingu-2 ezedlule", "434,773 ukubukwa"); the parsers read both languages.
var contentLanguage = "zu"

// requestLanguage keeps the player on English: it does not translate titles, and the playability reasons
// CheckPlayability reads are English.
func requestLanguage(endpoint string) string {
	if endpoint == "player" {
		return "en"
	}
	return contentLanguage
}

// Call posts to /youtubei/v1/{endpoint} as the given client and decodes the answer without its tracking members.
func (c *Client) Call(ctx context.Context, ci ClientInfo, endpoint string, body map[string]any) (map[string]any, error) {
	return c.call(ctx, ci, endpoint, body, trackingSkip)
}

// call is Call; members named in skip are left out of the decoded answer at any depth.
func (c *Client) call(ctx context.Context, ci ClientInfo, endpoint string, body map[string]any, skip map[string]bool) (map[string]any, error) {
	visitor := c.Visitor(ctx)
	if ci.Name == Web.Name {
		ci.Version = c.WebVersion()
	}
	client := map[string]any{"clientName": ci.Name, "clientVersion": ci.Version, "hl": requestLanguage(endpoint), "gl": "US"}
	if visitor != "" {
		client["visitorData"] = visitor
	}
	for k, v := range ci.Extra {
		client[k] = v
	}
	body["context"] = map[string]any{"client": client}
	b, _ := json.Marshal(body)
	res, err := c.send(ctx, ci, endpoint, b, visitor)
	if err != nil {
		c.noteAnswer(err)
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		c.noteStatus(res.StatusCode)
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		return nil, fmt.Errorf("%w %d on %s", ErrStatus, res.StatusCode, endpoint)
	}
	answer, err := decodePruned(res.Body, skip)
	c.noteAnswer(err)
	return answer, err
}

// send posts through the egress, and a /next or /search it refuses through the fallback exit when there is one.
func (c *Client) send(ctx context.Context, ci ClientInfo, endpoint string, b []byte, visitor string) (*http.Response, error) {
	exits := c.exits(endpoint)
	for _, hc := range exits[:len(exits)-1] {
		res, err := c.post(ctx, hc, ci, endpoint, b, visitor)
		if ctx.Err() != nil || err == nil && res.StatusCode != http.StatusForbidden {
			return res, err
		}
		if err == nil {
			res.Body.Close()
			c.refusedBy(hc, endpoint)
		}
	}
	return c.post(ctx, exits[len(exits)-1], ci, endpoint, b, visitor)
}

// post tries once more after a transport error: a single refused handshake would otherwise fail the page, and the
// public cache then keeps refusing it for 30 seconds. Every endpoint sent through call only reads.
func (c *Client) post(ctx context.Context, hc *http.Client, ci ClientInfo, endpoint string, b []byte, visitor string) (*http.Response, error) {
	var err error
	for try := range 2 {
		if f := c.cut.Load(); try > 0 && f != nil {
			(*f)(ctx)
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", "https://www.youtube.com/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", ci.UA)
		req.Header.Set("X-YouTube-Client-Name", strconv.Itoa(ci.ID))
		req.Header.Set("X-YouTube-Client-Version", ci.Version)
		if visitor != "" {
			req.Header.Set("X-Goog-Visitor-Id", visitor)
		}
		var res *http.Response
		if res, err = hc.Do(req); err == nil || ctx.Err() != nil {
			return res, err
		}
	}
	var slow net.Error
	if errors.As(err, &slow) && slow.Timeout() {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %w", ErrCut, err)
}

// Reset drops the visitor id, the remembered comment tokens and the idle connections, after the egress changed.
func (c *Client) Reset() int {
	c.mu.Lock()
	c.vis, c.at = "", time.Time{}
	c.mu.Unlock()
	n := 0
	c.commentTokens.Range(func(k, _ any) bool {
		c.commentTokens.Delete(k)
		n++
		return true
	})
	c.http.CloseIdleConnections()
	c.nextHeld.Store(0)
	c.searchHeld.Store(0)
	return n
}
