package plugins

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"typetype.dev/server/internal/netguard"
)

const (
	maxSocketsPerUser   = 2
	maxSocketsPerPlugin = 200
	maxSendFrame        = 64 << 10
	maxReadFrame        = 8 << 20
	framesPerMinute     = 120
	sendsPerMinute      = 120
	dialTimeout         = 10 * time.Second
	writeTimeout        = 5 * time.Second
	reopenBase          = time.Second
	reopenMax           = 5 * time.Minute
	stableSocket        = time.Minute
)

// dialer opens plugin sockets the way fetcher sends requests: approved hosts and public addresses only.
type dialer struct {
	client  *http.Client
	proxied bool
}

func newDialer(proxy string) *dialer {
	t := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, Control: netguard.PublicOnly}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	d := &dialer{}
	if u, err := url.Parse(proxy); err == nil && proxy != "" {
		t.Proxy = http.ProxyURL(u)
		t.DialContext = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
		d.proxied = true
	}
	d.client = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return d
}

// socket is one WebSocket a plugin holds open for one user.
type socket struct {
	id      string
	sess    *session
	ctx     context.Context
	cancel  context.CancelFunc
	conn    atomic.Pointer[websocket.Conn]
	opened  atomic.Int64
	closed  atomic.Bool
	sends   *window
	frames  *window
	mu      sync.Mutex
	dropped int
}

func (s *socket) close() {
	if s.closed.Swap(true) {
		return
	}
	s.sess.m.sessions.socketGone(s.sess.key.plugin)
	if c := s.conn.Load(); c != nil {
		c.Close(websocket.StatusNormalClosure, "")
	}
	s.cancel()
}

// gone removes the socket from its session and tells the plugin why, unless the plugin closed it itself.
func (s *socket) gone(reason string) {
	r := &s.sess.res
	r.mu.Lock()
	if r.sockets[s.id] == s {
		delete(r.sockets, s.id)
	}
	if !s.closed.Load() {
		r.backoff(time.Now(), s.opened.Load())
	}
	r.mu.Unlock()
	if s.closed.Load() {
		return
	}
	s.close()
	s.deliver(SocketMessage{Closed: true, Reason: reason})
}

func (s *socket) deliver(msg SocketMessage) {
	msg.Socket = s.id
	s.sess.push(job{fn: FnSocketMessage, in: func(a AccountRef) any {
		msg.Account = a
		return msg
	}})
}

func (s *socket) run(d *dialer, target string, header http.Header) {
	ctx, cancel := context.WithTimeout(s.ctx, dialTimeout)
	conn, _, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPClient: d.client, HTTPHeader: header})
	cancel()
	if err != nil {
		s.gone(dialFailure(err))
		return
	}
	conn.SetReadLimit(maxReadFrame)
	s.opened.Store(time.Now().UnixMilli())
	s.conn.Store(conn)
	if s.closed.Load() {
		conn.Close(websocket.StatusNormalClosure, "")
		return
	}
	for {
		typ, data, err := conn.Read(s.ctx)
		if err != nil {
			reason := "closed"
			if st := websocket.CloseStatus(err); st != -1 {
				reason = "closed " + st.String()
			}
			s.gone(reason)
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		switch {
		case len(data) > maxSocketFrame:
			s.deliver(SocketMessage{TooLarge: true})
		case !s.frames.allow(time.Now()):
			s.mu.Lock()
			s.dropped++
			s.mu.Unlock()
		default:
			s.mu.Lock()
			dropped := s.dropped
			s.dropped = 0
			s.mu.Unlock()
			s.deliver(SocketMessage{Text: string(data), Dropped: dropped})
		}
	}
}

func dialFailure(err error) string {
	switch {
	case errors.Is(err, netguard.ErrNonPublic):
		return "private_address"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "network"
}

func openSocket(ctx context.Context, s *callState, sess *session, req SocketOpen) HostResult {
	u, err := url.Parse(req.URL)
	switch {
	case !handleRe.MatchString(req.ID):
		return refused("bad_request", "a socket id is 1 to 40 letters, digits, dots, dashes or underscores")
	case err != nil || u.Scheme != "wss" || u.User != nil || u.Port() != "" && u.Port() != "443":
		return refused("bad_url", "wss:// on the default port required")
	case !s.m.policy().AllowsSocket(u.Hostname()):
		return refused("forbidden_host", u.Hostname()+" is not in network.sockets")
	}
	d := s.m.env.sockets
	if d.proxied {
		if err := netguard.CheckHost(ctx, u.Hostname()); err != nil {
			return refused("private_address", u.Hostname())
		}
	}
	header := http.Header{}
	for k, v := range req.Headers {
		lk := strings.ToLower(k)
		if !droppedHeaders[lk] && !strings.HasPrefix(lk, "sec-websocket-") && len(v) <= 8<<10 {
			header.Set(k, v)
		}
	}
	header.Set("User-Agent", fetchUserAgent)
	r := &sess.res
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case time.Now().Before(r.retryAt):
		return refused("too_soon", fmt.Sprintf("open a socket again in %d ms", time.Until(r.retryAt).Milliseconds()))
	case r.sockets[req.ID] != nil:
		return refused("already_open", "socket "+req.ID+" is already open")
	case len(r.sockets) >= maxSocketsPerUser:
		return refused("too_many_sockets", "at most 2 sockets per user")
	case !sess.m.sessions.socketOpened(sess.key.plugin):
		return refused("too_many_sockets", "this plugin holds as many sockets as the server allows")
	}
	sctx, cancel := context.WithCancel(sess.ctx)
	sock := &socket{id: req.ID, sess: sess, ctx: sctx, cancel: cancel, sends: &window{n: sendsPerMinute}, frames: &window{n: framesPerMinute}}
	r.sockets[req.ID] = sock
	go sock.run(d, u.String(), header)
	return HostResult{Ok: true}
}

func sendSocket(ctx context.Context, _ *callState, sess *session, req SocketSend) HostResult {
	r := &sess.res
	r.mu.Lock()
	sock := r.sockets[req.ID]
	r.mu.Unlock()
	var conn *websocket.Conn
	if sock != nil {
		conn = sock.conn.Load()
	}
	switch {
	case conn == nil:
		return refused("not_open", "socket "+req.ID+" is not open")
	case len(req.Text) > maxSendFrame:
		return refused("too_large", "a frame is at most 64 KiB")
	case !sock.sends.allow(time.Now()):
		return refused("too_many_requests", "at most 120 frames a minute per socket")
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := conn.Write(wctx, websocket.MessageText, []byte(req.Text)); err != nil {
		return refused("network", "the frame was not sent")
	}
	return HostResult{Ok: true}
}

func closeSocket(_ context.Context, _ *callState, sess *session, req Handle) HostResult {
	r := &sess.res
	r.mu.Lock()
	sock := r.sockets[req.ID]
	delete(r.sockets, req.ID)
	r.mu.Unlock()
	if sock != nil {
		sock.close()
	}
	return HostResult{Ok: true}
}
