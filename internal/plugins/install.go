package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNotFound   = errors.New("plugin not installed")
	ErrNoPrevious = errors.New("no previous version to go back to")
)

// ApprovalError asks the admin to approve the hosts a plugin version needs before it runs.
type ApprovalError struct{ Policy Policy }

func (e *ApprovalError) Error() string { return "the admin must approve this network policy" }

// Install fetches a plugin from the enabled indexes, checks it and puts it in service.
func (m *Manager) Install(ctx context.Context, id string, approve *Policy) error {
	m.admin.Lock()
	defer m.admin.Unlock()
	if r, _ := m.st.get(ctx, id); r != nil {
		return fmt.Errorf("%s is already installed", id)
	}
	return m.fromIndex(ctx, id, nil, approve)
}

// Update installs the newest release of an installed plugin and keeps the running one as the previous version.
func (m *Manager) Update(ctx context.Context, id string, approve *Policy) error {
	m.admin.Lock()
	defer m.admin.Unlock()
	r, err := m.st.get(ctx, id)
	if err != nil || r == nil {
		return ErrNotFound
	}
	if r.Tier == TierLocal {
		return fmt.Errorf("a local plugin is updated by uploading it again")
	}
	return m.fromIndex(ctx, id, r, approve)
}

func (m *Manager) fromIndex(ctx context.Context, id string, current *record, approve *Policy) error {
	if err := m.requireOn(); err != nil {
		return err
	}
	sources, err := m.st.sources(ctx)
	if err != nil {
		return err
	}
	e, err := m.cat.find(ctx, sources, id)
	if err != nil {
		return err
	}
	rel := e.Latest()
	if e.Category != CategoryService && e.Category != CategoryAccount || rel == nil {
		return fmt.Errorf("%s has no release this server can run", id)
	}
	if current != nil && current.Current.Version == rel.Version {
		return fmt.Errorf("%s %s is already the newest version", id, rel.Version)
	}
	wasm, err := m.cat.download(ctx, rel)
	if err != nil {
		return err
	}
	attested := strings.HasPrefix(rel.Attestation, "https://github.com/")
	if !attested && e.Tier != TierOfficial {
		return fmt.Errorf("the index lists no verified build attestation for %s %s", id, rel.Version)
	}
	r := &record{ID: id, Tier: e.Tier, SourceURL: e.Source, Repository: e.Repository, Attested: attested, Enabled: true,
		Current: Build{Version: rel.Version, SHA256: rel.SHA256, Commit: rel.Commit, wasm: wasm}, Settings: map[string]any{}}
	if current != nil {
		r.Settings, r.Installed, r.Policy = current.Settings, current.Installed, current.Policy
		prev := current.Current
		r.Previous = &prev
	}
	if err := m.commit(ctx, r, approve, rel.Version); err != nil {
		return err
	}
	m.storeIcon(ctx, id, e)
	return nil
}

// InstallLocal puts an uploaded plugin in service, for authors testing their own build.
func (m *Manager) InstallLocal(ctx context.Context, wasm []byte, approve *Policy) (string, error) {
	m.admin.Lock()
	defer m.admin.Unlock()
	if err := m.requireOn(); err != nil {
		return "", err
	}
	mod, err := m.rt.Load(ctx, wasm, nil)
	if err != nil {
		return "", err
	}
	id, version := mod.ref.ID, mod.ref.Version
	mod.close(ctx)
	sum := sha256.Sum256(wasm)
	r := &record{ID: id, Tier: TierLocal, Enabled: true, Settings: map[string]any{},
		Current: Build{Version: version, SHA256: hex.EncodeToString(sum[:]), wasm: wasm}}
	if cur, _ := m.st.get(ctx, id); cur != nil {
		if cur.Tier != TierLocal {
			return "", fmt.Errorf("%s is installed from an index; uninstall it first", id)
		}
		r.Settings, r.Installed, r.Policy = cur.Settings, cur.Installed, cur.Policy
		prev := cur.Current
		r.Previous = &prev
	}
	return id, m.commit(ctx, r, approve, version)
}

// commit loads r's code with its settings, asks for approval of new hosts, runs the manifest tests, stores the
// record and swaps the plugin in. Nothing changes if any step fails.
func (m *Manager) commit(ctx context.Context, r *record, approve *Policy, version string) error {
	mod, err := m.rt.Load(ctx, r.Current.wasm, r.Settings)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			mod.close(ctx)
		}
	}()
	if mod.ref.ID != r.ID || mod.ref.Version != version {
		return fmt.Errorf("the file is %s %s, the index says %s %s", mod.ref.ID, mod.ref.Version, r.ID, version)
	}
	if err := m.checkLinks(r.ID, mod.policy()); err != nil {
		return err
	}
	if asked := mod.policy(); !r.Policy.Covers(asked) {
		if approve == nil || !approve.Covers(asked) {
			asked.Denied = r.Policy.Denied
			return &ApprovalError{Policy: asked}
		}
		r.Policy, r.Policy.Denied = asked, knownPermissions(approve.Denied)
	}
	mod.deny(r.Policy.Denied)
	if err := runTests(ctx, mod); err != nil {
		return fmt.Errorf("activation test: %w", err)
	}
	if r.ServiceID, err = m.st.serviceID(ctx, r.ID); err != nil {
		return err
	}
	r.Quarantine, r.LastError = false, ""
	if err := m.st.save(ctx, r); err != nil {
		return err
	}
	ok = true
	m.register(r.ServiceID, mod)
	m.log.Info("plugin_activated", "plugin", r.ID, "version", version, "tier", r.Tier, "attested", r.Attested)
	return nil
}
