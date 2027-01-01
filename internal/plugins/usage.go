package plugins

import (
	"maps"
	"sync"
	"time"
)

const (
	historyPerUserMin = 30
	historyPerMin     = 600
	audioPerUserMin   = 60
	audioPerMin       = 600
)

// PermissionUse counts what a plugin did with one permission since the server started: totals only, never for whom.
type PermissionUse struct {
	Calls   int64 `json:"calls"`
	Refused int64 `json:"refused"`
}

// Usage is how many users turned a plugin on and how much it used each permission.
type Usage struct {
	Users       int                      `json:"users"`
	Permissions map[string]PermissionUse `json:"permissions"`
}

// usage counts and limits what a plugin asks for, per minute, for one user and for all of them.
type usage struct {
	mu    sync.Mutex
	use   map[string]PermissionUse
	all   map[string]*window
	users map[string]*window
	swept time.Time
}

func newUsage() *usage {
	return &usage{use: map[string]PermissionUse{}, users: map[string]*window{},
		all: map[string]*window{PermHistory: {n: historyPerMin}, PermAudio: {n: audioPerMin}}}
}

func (u *usage) note(perm string, refused bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := u.use[perm]
	n.Calls++
	if refused {
		n.Refused++
	}
	u.use[perm] = n
}

// allow says whether user may have one more perm this minute.
func (u *usage) allow(perm, user string, now time.Time) bool {
	perUser := map[string]int{PermHistory: historyPerUserMin, PermAudio: audioPerUserMin}[perm]
	u.mu.Lock()
	if now.Sub(u.swept) > time.Minute {
		maps.DeleteFunc(u.users, func(_ string, w *window) bool { return now.Sub(w.start) > time.Minute })
		u.swept = now
	}
	w := u.users[perm+"\x00"+user]
	if w == nil {
		w = &window{n: perUser}
		u.users[perm+"\x00"+user] = w
	}
	all := u.all[perm]
	u.mu.Unlock()
	return w.allow(now) && all.allow(now)
}

func (u *usage) snapshot(asked []string) map[string]PermissionUse {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]PermissionUse{}
	for _, perm := range asked {
		out[perm] = u.use[perm]
	}
	return out
}
