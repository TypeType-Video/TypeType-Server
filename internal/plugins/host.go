package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	extism "github.com/extism/go-sdk"
)

// KV is the server cache a plugin may use, under its own key prefix.
type KV interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
}

const (
	maxKVKey       = 200
	maxKVValue     = 256 << 10
	maxKVTTL       = 24 * time.Hour
	defaultKVTTL   = time.Hour
	maxLogLine     = 500
	logLinesPerMin = 30
	maxFetchBatch  = 8
	kvWritesPerMin = 600
	hostNamespace  = "extism:host/user"
)

type callKey struct{}

// callState travels with one plugin call so host functions know whose policy and budgets apply. account is set when
// the call runs for one user.
type callState struct {
	m       *module
	fetches atomic.Int32
	account *accountCall
}

func (s *callState) inputLimit() int {
	if s.account != nil {
		return maxAccountInput
	}
	return maxInputBytes
}

// fetch sends a request to an approved public host, or to an approved local address while the plugin runs for a user.
func (s *callState) fetch(ctx context.Context, req FetchRequest) FetchResponse {
	if s.account != nil && !s.account.answerBy.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, s.account.answerBy)
		defer cancel()
	}
	if s.account == nil || !strings.HasPrefix(req.URL, "http://") {
		return s.m.env.fetch.send(ctx, s.m.policy(), req, s.account != nil)
	}
	res := fetchLocal(ctx, s.m.env.local, s.m.policy(), req, s.account.piece.Sound)
	s.account.note(PermLocal, res.Error != nil && res.Error.Code == "forbidden_host")
	return res
}

func stateOf(ctx context.Context) *callState {
	s, _ := ctx.Value(callKey{}).(*callState)
	return s
}

func hostFunctions() []extism.HostFunction {
	fns := []extism.HostFunction{
		jsonHost("tt_http_fetch", func(ctx context.Context, s *callState, in []byte) any {
			var req FetchRequest
			if json.Unmarshal(in, &req) != nil {
				return failed("bad_request", "request is not a FetchRequest")
			}
			if s.fetches.Add(1) > maxFetchesPerCall {
				return failed("too_many_requests", "more than 24 requests in one call")
			}
			return s.fetch(ctx, req)
		}),
		jsonHost("tt_http_fetch_all", func(ctx context.Context, s *callState, in []byte) any {
			var reqs []FetchRequest
			if json.Unmarshal(in, &reqs) != nil || len(reqs) == 0 || len(reqs) > maxFetchBatch {
				return []FetchResponse{failed("bad_request", fmt.Sprintf("expected 1 to %d FetchRequests", maxFetchBatch))}
			}
			if s.fetches.Add(int32(len(reqs))) > maxFetchesPerCall {
				return []FetchResponse{failed("too_many_requests", "more than 24 requests in one call")}
			}
			out := make([]FetchResponse, len(reqs))
			var wg sync.WaitGroup
			for i, req := range reqs {
				wg.Go(func() { out[i] = s.fetch(ctx, req) })
			}
			wg.Wait()
			return out
		}),
		jsonHost("tt_kv_get", func(ctx context.Context, s *callState, in []byte) any {
			var key string
			if json.Unmarshal(in, &key) != nil || len(key) > maxKVKey || s.m.env.kv == nil {
				return nil
			}
			v, ok, err := s.m.env.kv.Get(ctx, s.m.kvPrefix()+key)
			if err != nil || !ok {
				return nil
			}
			return v
		}),
		jsonHost("tt_kv_set", func(ctx context.Context, s *callState, in []byte) any {
			var req KVSet
			switch {
			case json.Unmarshal(in, &req) != nil, len(req.Key) > maxKVKey, len(req.Value) > maxKVValue:
				return false
			case s.m.env.kv == nil, !s.m.kvWrites.allow(time.Now()):
				return false
			case s.account != nil && s.account.mentions(req.Key+"\x00"+req.Value):
				return false
			}
			ttl := time.Duration(req.TTLSeconds) * time.Second
			if ttl <= 0 {
				ttl = defaultKVTTL
			}
			return s.m.env.kv.Set(ctx, s.m.kvPrefix()+req.Key, req.Value, min(ttl, maxKVTTL)) == nil
		}),
	}
	for name, fn := range accountHostFunctions() {
		fns = append(fns, jsonHost(name, fn))
	}
	for i := range fns {
		fns[i].SetNamespace(hostNamespace)
	}
	return fns
}

// jsonHost wraps a host function that takes one JSON value and returns one: a pointer in, a pointer out.
func jsonHost(name string, fn func(ctx context.Context, s *callState, in []byte) any) extism.HostFunction {
	return extism.NewHostFunctionWithStack(name, func(ctx context.Context, p *extism.CurrentPlugin, stack []uint64) {
		s := stateOf(ctx)
		in, err := p.ReadBytes(stack[0])
		if err != nil || s == nil {
			stack[0] = 0
			return
		}
		out, _ := json.Marshal(fn(ctx, s, in))
		off, err := p.WriteBytes(out)
		if err != nil {
			stack[0] = 0
			return
		}
		stack[0] = off
	}, []extism.ValueType{extism.ValueTypePTR}, []extism.ValueType{extism.ValueTypePTR})
}

// window allows n events per minute.
type window struct {
	mu    sync.Mutex
	start time.Time
	count int
	n     int
}

func (w *window) allow(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if now.Sub(w.start) >= time.Minute {
		w.start, w.count = now, 0
	}
	w.count++
	return w.count <= w.n
}

// logger writes what a plugin logs, except while it runs for a user: what it holds then is theirs, so nothing it
// says reaches the server logs.
func (m *module) logger(log *slog.Logger, st *callState) func(extism.LogLevel, string) {
	return func(level extism.LogLevel, msg string) {
		if st.account != nil || !m.logLines.allow(time.Now()) {
			return
		}
		if len(msg) > maxLogLine {
			msg = msg[:maxLogLine]
		}
		l := slog.LevelInfo
		switch level {
		case extism.LogLevelError:
			l = slog.LevelError
		case extism.LogLevelWarn:
			l = slog.LevelWarn
		case extism.LogLevelDebug, extism.LogLevelTrace:
			l = slog.LevelDebug
		}
		log.Log(context.Background(), l, "plugin_log", "plugin", m.ref.ID, "version", m.ref.Version, "msg", msg)
	}
}
