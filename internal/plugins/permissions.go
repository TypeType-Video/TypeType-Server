package plugins

import (
	"context"
	"slices"
)

// Permissions an admin grants one by one. The first three are about a user's own data: that user accepts each of
// them too before the plugin gets anything.
const (
	PermPlayback = "playback"
	PermHistory  = "history"
	PermAudio    = "audio"
	PermLocal    = "local"
)

var (
	accountPermissions = []string{PermPlayback, PermHistory, PermAudio}
	permissions        = append(slices.Clone(accountPermissions), PermLocal)
)

// asks says whether the plugin wants perm, whatever the admin answered.
func (p Policy) asks(perm string) bool {
	switch perm {
	case PermPlayback:
		return p.Playback
	case PermHistory:
		return p.History
	case PermAudio:
		return p.Audio
	case PermLocal:
		return len(p.Local) > 0
	}
	return false
}

// Grants says whether the plugin may use perm: it asks for it and the admin did not refuse it.
func (p Policy) Grants(perm string) bool { return p.asks(perm) && !slices.Contains(p.Denied, perm) }

// forAccounts lists what the plugin may receive from the users who accept it.
func (p Policy) forAccounts() []string {
	out := []string{}
	for _, perm := range accountPermissions {
		if p.Grants(perm) {
			out = append(out, perm)
		}
	}
	return out
}

// asked lists every permission the running version wants, refused ones included.
func (p *Plugin) asked() []string {
	pol := p.Policy()
	return slices.DeleteFunc(slices.Clone(permissions), func(perm string) bool { return !pol.asks(perm) })
}

func knownPermissions(list []string) []string {
	out := []string{}
	for _, perm := range permissions {
		if slices.Contains(list, perm) {
			out = append(out, perm)
		}
	}
	return out
}

// SetDenied changes which permissions the admin refuses. It applies at once to the running plugin: the sessions it
// keeps for users end, and start again with what is left.
func (m *Manager) SetDenied(ctx context.Context, id string, denied []string) error {
	m.admin.Lock()
	defer m.admin.Unlock()
	r, err := m.st.get(ctx, id)
	if err != nil {
		return err
	}
	if r == nil {
		return ErrNotFound
	}
	r.Policy.Denied = knownPermissions(denied)
	if err := m.st.save(ctx, r); err != nil {
		return err
	}
	if p := m.ByID(id); p != nil {
		p.module().deny(r.Policy.Denied)
		m.endPlugin(id)
	}
	m.log.Info("plugin_permissions", "plugin", id, "denied", r.Policy.Denied)
	return nil
}
