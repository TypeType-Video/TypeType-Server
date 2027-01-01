package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"typetype.dev/server/internal/httpx"
)

var cacheTTL = map[string]time.Duration{
	FnSearch: 10 * time.Minute, FnVideo: 5 * time.Minute, FnChannel: 15 * time.Minute,
	FnComments: 5 * time.Minute, FnTrending: 30 * time.Minute, FnResolveURL: 24 * time.Hour,
}

// Plugin is an installed plugin as the rest of the server sees it: one active module behind a breaker.
type Plugin struct {
	ServiceID int
	mu        sync.RWMutex
	mod       *module
	breaker   *breaker
	stats     *metrics
	usage     *usage
	ears      chan struct{}
	since     time.Time
	kv        KV
	log       *slog.Logger
	onTrip    func(*Plugin)
	onRecord  func(*Plugin)
}

func newPlugin(serviceID int, m *module, kv KV, log *slog.Logger) *Plugin {
	return &Plugin{ServiceID: serviceID, mod: m, breaker: newBreaker(), stats: newMetrics(), usage: newUsage(), ears: make(chan struct{}, audioAtOnce), since: time.Now(), kv: kv, log: log}
}

func (p *Plugin) module() *module {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.mod
}

func (p *Plugin) Manifest() *Manifest { return p.module().manifest }
func (p *Plugin) Policy() Policy      { return p.module().policy() }
func (p *Plugin) Ref() Ref            { return p.module().ref }

// swap puts a new module in place with fresh metrics and returns the old one, still to be closed.
func (p *Plugin) swap(m *module) *module {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := p.mod
	p.mod, p.stats, p.since = m, newMetrics(), time.Now()
	p.breaker.reset()
	return old
}

func (p *Plugin) Search(ctx context.Context, query, page string) (*SearchPage, *Error) {
	return invoke[SearchPage](ctx, p, FnSearch, query, SearchRequest{Query: query, Page: page})
}

func (p *Plugin) Video(ctx context.Context, url string) (*Video, *Error) {
	return invoke[Video](ctx, p, FnVideo, url, URLRequest{URL: url})
}

func (p *Plugin) Channel(ctx context.Context, url, page string) (*Channel, *Error) {
	return invoke[Channel](ctx, p, FnChannel, url, URLRequest{URL: url, Page: page})
}

func (p *Plugin) Comments(ctx context.Context, url, page string) (*CommentPage, *Error) {
	return invoke[CommentPage](ctx, p, FnComments, url, URLRequest{URL: url, Page: page})
}

func (p *Plugin) Trending(ctx context.Context, page string) (*VideoPage, *Error) {
	return invoke[VideoPage](ctx, p, FnTrending, page, PageRequest{Page: page})
}

// Resolve says what a link of the plugin points at. A plugin without resolve_url treats every link as a video.
func (p *Plugin) Resolve(ctx context.Context, url string) string {
	r, err := invoke[Resolved](ctx, p, FnResolveURL, url, URLRequest{URL: url})
	if err != nil {
		if err.Code == CodeUnsupported {
			return KindVideo
		}
		return KindUnknown
	}
	return r.Kind
}

func invoke[T any](ctx context.Context, p *Plugin, fn, arg string, in any) (*T, *Error) {
	m := p.module()
	if fn != FnResolveURL && !m.manifest.Has(fn) {
		return nil, pluginErr(m.ref, fn, CodeUnsupported, "capability not declared")
	}
	in2, _ := json.Marshal(in)
	sum := sha256.Sum256(in2)
	key := "plugin-cache:" + m.ref.ID + ":" + m.ref.Version + ":" + fn + ":" + hex.EncodeToString(sum[:12])
	out := new(T)
	if p.kv != nil {
		if v, ok, _ := p.kv.Get(ctx, key); ok && json.Unmarshal([]byte(v), out) == nil {
			return out, nil
		}
	}
	now := time.Now()
	if !p.breaker.allow(now) {
		state, until := p.breaker.snapshot(now)
		e := pluginErr(m.ref, fn, CodeDisabled, "breaker "+state)
		if !until.IsZero() {
			e.Detail += " until " + until.UTC().Format(time.RFC3339)
		}
		return nil, e
	}
	err := m.call(ctx, fn, in, out)
	if err == nil {
		if verr := check(m.policy(), out); verr != nil {
			err = pluginErr(m.ref, fn, CodeInvalidOutput, verr.Error())
		}
	}
	p.record(ctx, m, fn, arg, time.Since(now), err)
	if err != nil {
		return nil, err
	}
	if p.kv != nil {
		if b, merr := json.Marshal(out); merr == nil {
			p.kv.Set(ctx, key, string(b), cacheTTL[fn])
		}
	}
	return out, nil
}

func (p *Plugin) record(ctx context.Context, m *module, fn, arg string, d time.Duration, err *Error) {
	if err != nil && err.Source == SourceCaller {
		p.breaker.abandon()
		return
	}
	faulty := err != nil && err.countsAgainst()
	tripped := p.breaker.done(time.Now(), faulty)
	var f *Failure
	if err != nil {
		if len(arg) > 200 {
			arg = arg[:200]
		}
		f = &Failure{At: time.Now().UnixMilli(), Function: fn, Argument: arg, Code: err.Code, Source: err.Source,
			Detail: err.Detail, RequestID: httpx.RequestID(ctx)}
		state, _ := p.breaker.snapshot(time.Now())
		p.log.Warn("plugin_call", "plugin", m.ref.ID, "version", m.ref.Version, "fn", fn, "arg", arg, "code", err.Code,
			"source", err.Source, "detail", err.Detail, "breaker", state, "requestId", f.RequestID)
	}
	p.stats.record(d, f)
	if tripped && p.onTrip != nil {
		p.onTrip(p)
	}
	if faulty && p.onRecord != nil {
		p.onRecord(p)
	}
}

type Status struct {
	ServiceID      int       `json:"serviceId"`
	Manifest       *Manifest `json:"manifest"`
	Policy         Policy    `json:"policy"`
	Breaker        string    `json:"breaker"`
	SuspendedUntil int64     `json:"suspendedUntil,omitempty"`
	ActiveSince    int64     `json:"activeSince"`
	Stats          Stats     `json:"stats"`
	Usage          *Usage    `json:"usage,omitempty"`
}

func (p *Plugin) Status() Status {
	m := p.module()
	state, until := p.breaker.snapshot(time.Now())
	s := Status{ServiceID: p.ServiceID, Manifest: m.manifest, Policy: m.policy(), Breaker: state, Stats: p.stats.snapshot()}
	p.mu.RLock()
	s.ActiveSince = p.since.UnixMilli()
	p.mu.RUnlock()
	if !until.IsZero() && state == CircuitOpen {
		s.SuspendedUntil = until.UnixMilli()
	}
	return s
}
