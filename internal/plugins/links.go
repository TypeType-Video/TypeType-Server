package plugins

import (
	"context"
	"slices"
	"sync"
)

// links is who turned which plugin on and what they accepted it receives, kept in memory so a playback report finds
// its plugins without a query.
type links struct {
	mu sync.RWMutex
	by map[string]map[string][]string
}

func (l *links) set(plugin, user string, accepted []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]map[string][]string{}
	}
	if l.by[plugin] == nil {
		l.by[plugin] = map[string][]string{}
	}
	l.by[plugin][user] = accepted
}

func (l *links) drop(plugin, user string) {
	l.mu.Lock()
	delete(l.by[plugin], user)
	l.mu.Unlock()
}

func (l *links) replace(by map[string]map[string][]string) {
	l.mu.Lock()
	l.by = by
	l.mu.Unlock()
}

// allows says whether user turned plugin on and accepted that it receives perm.
func (l *links) allows(plugin, user, perm string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return slices.Contains(l.by[plugin][user], perm)
}

func (l *links) count(plugin string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.by[plugin])
}

func (l *links) dropPlugin(plugin string) {
	l.mu.Lock()
	delete(l.by, plugin)
	l.mu.Unlock()
}

func (l *links) dropUsers(users []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, u := range users {
		for _, set := range l.by {
			delete(set, u)
		}
	}
}

// SuspensionsChanged cuts every plugin off from the users suspended since, and gives back those who no longer are.
func (m *Manager) SuspensionsChanged(ctx context.Context) {
	if m == nil {
		return
	}
	gone, err := m.st.suspendedAccounts(ctx)
	if err != nil {
		m.log.Warn("plugin_accounts", "err", err)
		return
	}
	m.ForgetUsers(gone)
	by, err := m.st.accountLinks(ctx)
	if err != nil {
		m.log.Warn("plugin_accounts", "err", err)
		return
	}
	for plugin, users := range by {
		for user, accepted := range users {
			m.links.set(plugin, user, accepted)
		}
	}
}
