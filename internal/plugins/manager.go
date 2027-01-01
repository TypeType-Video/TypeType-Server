package plugins

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	rollbackWindow   = 30 * time.Minute
	rollbackMinCalls = 10
	rollbackRate     = 0.5
)

type Options struct {
	Limits         Limits
	OfficialIndex  string
	CommunityIndex string
	Proxy          string
	CacheDir       string
	MediaKey       []byte
	SecretKey      string
	AccountKey     []byte
	// Own are the URLs of the services TypeType uses, which no plugin reaches as a local address.
	Own []string
}

// Manager owns every installed plugin: it loads them, routes requests to them and applies admin changes.
type Manager struct {
	rt       *Runtime
	st       *store
	cat      *catalog
	media    *signer
	vault    *vault
	links    *links
	sessions *sessionTable
	playing  *playing
	log      *slog.Logger
	admin    sync.Mutex
	on       atomic.Bool
	mu       sync.RWMutex
	byID     map[string]*Plugin
	bySvc    map[int]*Plugin
	fails    map[string]string
	icons    map[int]string
	ready    chan struct{}
	trace    func(fn string, took time.Duration, err *Error)
	history  func(ctx context.Context, user string, at int64, id string, limit int) (HistoryPage, error)
}

var errUnapproved = errors.New("the approved network policy does not cover this plugin")

func NewManager(db *pgxpool.Pool, kv KV, log *slog.Logger, o Options) *Manager {
	compileDir := ""
	if o.CacheDir != "" {
		compileDir = o.CacheDir + "/compiled"
	}
	m := &Manager{rt: NewRuntime(o.Limits, kv, log, o.Proxy, compileDir, o.Own...), st: &store{db: db}, cat: newCatalog(),
		media: &signer{key: o.MediaKey}, vault: newVault(o.SecretKey, o.AccountKey), links: &links{}, playing: &playing{},
		log: log, byID: map[string]*Plugin{}, bySvc: map[int]*Plugin{}, fails: map[string]string{}, ready: make(chan struct{})}
	m.sessions = &sessionTable{by: map[sessKey]*session{}, m: m}
	m.history = m.st.history
	return m
}

// Start loads the installed plugins in the background when plugins are on: a plugin that fails is marked failed and
// never holds the server back.
func (m *Manager) Start(ctx context.Context, official, community string) {
	go m.sweep(nil)
	go func() {
		defer close(m.ready)
		m.admin.Lock()
		defer m.admin.Unlock()
		if err := m.st.seedSources(ctx, official, community); err != nil {
			m.log.Warn("plugin_sources", "err", err)
		}
		m.loadIcons(ctx)
		if by, err := m.st.accountLinks(ctx); err == nil {
			m.links.replace(by)
		} else {
			m.log.Warn("plugin_accounts", "err", err)
		}
		on, err := m.st.systemOn(ctx)
		if err != nil {
			m.log.Warn("plugin_system", "err", err)
			return
		}
		m.on.Store(on)
		if !on {
			return
		}
		if err := m.loadEnabled(ctx); err != nil {
			m.log.Warn("plugin_load", "err", err)
		}
	}()
}

// Ready is closed once the installed plugins have been loaded or marked failed.
func (m *Manager) Ready() <-chan struct{} { return m.ready }

func (m *Manager) fail(id, reason string) {
	m.log.Error("plugin_failed", "plugin", id, "reason", reason)
	m.mu.Lock()
	m.fails[id] = reason
	m.mu.Unlock()
}

// activate loads a record's code and puts it in service; the approved policy must cover what the code asks for.
func (m *Manager) activate(ctx context.Context, r *record, wasm []byte) error {
	mod, err := m.rt.Load(ctx, wasm, r.Settings)
	if err != nil {
		return err
	}
	if mod.ref.ID != r.ID || !r.Policy.Covers(mod.policy()) {
		mod.close(ctx)
		return errUnapproved
	}
	mod.deny(r.Policy.Denied)
	m.register(r.ServiceID, mod)
	return nil
}

func (m *Manager) register(serviceID int, mod *module) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.fails, mod.ref.ID)
	if p := m.byID[mod.ref.ID]; p != nil {
		old := p.swap(mod)
		go old.retire()
		go m.endPlugin(mod.ref.ID)
		return
	}
	p := newPlugin(serviceID, mod, m.rt.env.kv, m.log)
	p.onTrip = m.quarantine
	p.onRecord = m.watchUpdate
	m.byID[mod.ref.ID], m.bySvc[serviceID] = p, p
}

func (m *Manager) unregister(id string) {
	m.mu.Lock()
	p := m.byID[id]
	delete(m.byID, id)
	if p != nil {
		delete(m.bySvc, p.ServiceID)
	}
	m.mu.Unlock()
	if p != nil {
		go p.module().retire()
	}
	m.endPlugin(id)
}

func (m *Manager) quarantine(p *Plugin) {
	ref := p.Ref()
	m.log.Error("plugin_quarantined", "plugin", ref.ID, "version", ref.Version)
	m.endPlugin(ref.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m.st.setState(ctx, ref.ID, true, true, "quarantined after repeated failures")
}

// retire waits for the calls still running on a replaced module, then frees it.
func (mod *module) retire() {
	deadline := time.After(mod.limits.CallTime + 2*time.Second)
	for range cap(mod.slots) {
		select {
		case mod.slots <- struct{}{}:
		case <-deadline:
		}
	}
	mod.close(context.Background())
}

func (m *Manager) ByService(id int) *Plugin {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.bySvc[id]
}

func (m *Manager) ByID(id string) *Plugin {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.byID[id]
}

// ForURL returns the plugin whose network.urls owns raw, if any.
func (m *Manager) ForURL(raw string) *Plugin {
	if m == nil {
		return nil
	}
	if u, err := url.Parse(raw); err != nil || u.Host == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.byID))
	for id := range m.byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if p := m.byID[id]; p.Policy().OwnsURL(raw) {
			return p
		}
	}
	return nil
}

// Active lists the plugins in service, by service id.
func (m *Manager) Active() []*Plugin {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Plugin, 0, len(m.byID))
	for _, p := range m.byID {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *Plugin) int { return a.ServiceID - b.ServiceID })
	return out
}
