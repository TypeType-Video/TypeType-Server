package plugins

import (
	"context"
	"errors"
)

var ErrNeedsAcknowledge = errors.New("enabling community plugins needs the warning to be acknowledged")

// Installed is a plugin as the admin pages show it.
type Installed struct {
	ID          string         `json:"id"`
	ServiceID   int            `json:"serviceId"`
	Tier        string         `json:"tier"`
	Repository  string         `json:"repository"`
	Current     Build          `json:"current"`
	Previous    *Build         `json:"previous"`
	Attested    bool           `json:"attested"`
	Enabled     bool           `json:"enabled"`
	Quarantined bool           `json:"quarantined"`
	Settings    map[string]any `json:"settings"`
	Approved    Policy         `json:"approvedPolicy"`
	LastError   string         `json:"lastError"`
	LoadError   string         `json:"loadError,omitempty"`
	Status      *Status        `json:"status"`
	Icon        string         `json:"icon,omitempty"`
	InstalledAt int64          `json:"installedAt"`
	UpdatedAt   int64          `json:"updatedAt"`
}

func (m *Manager) Installed(ctx context.Context) ([]Installed, error) {
	records, err := m.st.all(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Installed, 0, len(records))
	for _, r := range records {
		in := Installed{ID: r.ID, ServiceID: r.ServiceID, Tier: r.Tier, Repository: r.Repository, Current: r.Current,
			Previous: r.Previous, Attested: r.Attested, Enabled: r.Enabled, Quarantined: r.Quarantine, Settings: r.Settings,
			Approved: r.Policy, LastError: r.LastError, InstalledAt: r.Installed, UpdatedAt: r.Updated}
		in.Icon = IconPath(r.ServiceID, m.IconVersion(r.ServiceID))
		m.mu.RLock()
		in.LoadError = m.fails[r.ID]
		p := m.byID[r.ID]
		m.mu.RUnlock()
		if p != nil {
			s := p.Status()
			if s.Manifest.ForAccounts() {
				s.Usage = &Usage{Users: m.links.count(r.ID), Permissions: p.usage.snapshot(p.asked())}
			}
			in.Status = &s
			in.Quarantined = in.Quarantined || s.Breaker == CircuitQuarantine
		}
		out = append(out, in)
	}
	return out, nil
}

// CatalogEntry is an index entry with what this server already runs of it.
type CatalogEntry struct {
	Entry
	Installed string `json:"installedVersion,omitempty"`
	IconData  string `json:"iconData,omitempty"`
}

func (m *Manager) Catalog(ctx context.Context, q string) ([]CatalogEntry, []SourceProblem, error) {
	if err := m.requireOn(); err != nil {
		return nil, nil, err
	}
	sources, err := m.st.sources(ctx)
	if err != nil {
		return nil, nil, err
	}
	entries, problems := m.cat.search(ctx, sources, q)
	for _, p := range problems {
		m.log.Warn("plugin_source", "url", p.URL, "code", p.Code, "status", p.Status, "detail", p.Detail)
	}
	records, err := m.st.all(ctx)
	if err != nil {
		return nil, nil, err
	}
	versions := map[string]string{}
	for _, r := range records {
		versions[r.ID] = r.Current.Version
	}
	out := make([]CatalogEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, CatalogEntry{Entry: e, Installed: versions[e.ID]})
	}
	m.inlineIcons(ctx, out)
	return out, problems, nil
}

// SetEnabled turns a plugin on or off; turning it on also lifts a quarantine.
func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) error {
	m.admin.Lock()
	defer m.admin.Unlock()
	r, err := m.st.get(ctx, id)
	if err != nil || r == nil {
		return ErrNotFound
	}
	if !enabled {
		m.unregister(id)
		return m.st.setState(ctx, id, false, r.Quarantine, r.LastError)
	}
	if !m.on.Load() {
		return m.st.setState(ctx, id, true, false, "")
	}
	if err := m.checkLinks(id, r.Policy); err != nil {
		return err
	}
	if err := m.activate(ctx, r, r.Current.wasm); err != nil {
		m.fail(id, err.Error())
		return err
	}
	if p := m.ByID(id); p != nil {
		p.breaker.reset()
	}
	return m.st.setState(ctx, id, true, false, "")
}

func (m *Manager) Uninstall(ctx context.Context, id string) error {
	m.admin.Lock()
	defer m.admin.Unlock()
	m.unregister(id)
	m.mu.Lock()
	delete(m.fails, id)
	m.mu.Unlock()
	if err := m.st.remove(ctx, id); err != nil {
		return err
	}
	if err := m.st.dropPluginAccounts(ctx, id); err != nil {
		return err
	}
	m.links.dropPlugin(id)
	m.loadIcons(ctx)
	return nil
}

// SetSettings applies new settings; settings that widen the network policy need the admin's approval.
func (m *Manager) SetSettings(ctx context.Context, id string, settings map[string]any, approve *Policy) error {
	m.admin.Lock()
	defer m.admin.Unlock()
	if err := m.requireOn(); err != nil {
		return err
	}
	r, err := m.st.get(ctx, id)
	if err != nil || r == nil {
		return ErrNotFound
	}
	r.Settings = settings
	return m.commit(ctx, r, approve, r.Current.Version)
}

func (m *Manager) Sources(ctx context.Context) ([]Source, error) { return m.st.sources(ctx) }

func (m *Manager) SetSource(ctx context.Context, url string, enabled, acknowledged bool) error {
	sources, err := m.st.sources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		if s.URL != url {
			continue
		}
		if enabled && s.Tier == TierCommunity && !acknowledged {
			return ErrNeedsAcknowledge
		}
		return m.st.setSource(ctx, url, enabled)
	}
	return ErrNotFound
}
