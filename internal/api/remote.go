package api

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type remoteHub struct {
	mu      sync.Mutex
	tvs     map[string]map[string]*remoteTV // account -> device id -> TV
	limit   int
	perSec  int
	now     func() time.Time
	nextGen uint64
}

type remoteTV struct {
	gen      uint64
	state    remoteState
	commands chan []byte
	watchers map[chan serverEvent]struct{}
	window   time.Time
	sent     int
}

type remoteState struct {
	DeviceID   string       `json:"deviceId"`
	Name       string       `json:"name"`
	Screen     string       `json:"screen"`
	Video      *remoteVideo `json:"video"`
	PositionMs int64        `json:"positionMs"`
	DurationMs int64        `json:"durationMs"`
	Playing    bool         `json:"playing"`
	UpdatedAt  int64        `json:"updatedAt"`
}

type remoteVideo struct {
	URL             string `json:"url"`
	Title           string `json:"title"`
	Channel         string `json:"channel"`
	Thumbnail       string `json:"thumbnail"`
	DurationSeconds int64  `json:"durationSeconds,omitempty"`
}

type remoteCommand struct {
	Kind       string       `json:"kind"`
	PositionMs *int64       `json:"positionMs,omitempty"`
	SkipMs     *int64       `json:"skipMs,omitempty"`
	URL        string       `json:"url,omitempty"`
	Key        string       `json:"key,omitempty"`
	Text       string       `json:"text,omitempty"`
	Name       string       `json:"name,omitempty"`
	Video      *remoteVideo `json:"video,omitempty"`
}

var (
	remoteDeviceID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	remoteKeys     = map[string]bool{"up": true, "down": true, "left": true, "right": true, "ok": true, "back": true, "home": true, "volume_up": true, "volume_down": true, "mute": true}
	remoteScreens  = map[string]bool{"home": true, "browse": true, "search": true, "detail": true, "player": true, "settings": true, "screensaver": true, remoteStandby: true}
)

const (
	remoteNameMax = 40
	remoteTextMax = 200
	remoteURLMax  = 512

	// The app is closed but answers: an open command starts it.
	remoteStandby = "standby"
)

func newRemoteHub() *remoteHub {
	return &remoteHub{tvs: map[string]map[string]*remoteTV{}, limit: 8, perSec: 20, now: time.Now}
}

func cleanName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > remoteNameMax {
		name = string(r[:remoteNameMax])
	}
	return name
}

func (c *remoteCommand) valid() bool {
	switch c.Kind {
	case "play", "pause", "wake":
		return true
	case "seek":
		return c.PositionMs != nil && *c.PositionMs >= 0
	case "skip":
		return c.SkipMs != nil && *c.SkipMs >= -600_000 && *c.SkipMs <= 600_000
	case "open":
		return webURL(c.URL) && (c.PositionMs == nil || *c.PositionMs >= 0)
	case "queue", "queue_next":
		v := c.Video
		if v == nil || !webURL(v.URL) || (v.Thumbnail != "" && !webURL(v.Thumbnail)) {
			return false
		}
		v.Title = trimRunes(strings.TrimSpace(v.Title), 300)
		v.Channel = trimRunes(strings.TrimSpace(v.Channel), 120)
		v.DurationSeconds = max(v.DurationSeconds, 0)
		return true
	case "key":
		return remoteKeys[c.Key]
	case "text":
		return len([]rune(c.Text)) <= remoteTextMax
	case "rename":
		c.Name = cleanName(c.Name)
		return c.Name != ""
	}
	return false
}

func webURL(u string) bool {
	return u != "" && len(u) <= remoteURLMax && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://"))
}

func (h *remoteHub) connect(account, deviceID, name string, standby bool) (<-chan []byte, uint64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tvs := h.tvs[account]
	if tvs == nil {
		tvs = map[string]*remoteTV{}
		h.tvs[account] = tvs
	}
	old := tvs[deviceID]
	if old == nil && len(tvs) >= h.limit {
		return nil, 0, false
	}
	h.nextGen++
	tv := &remoteTV{gen: h.nextGen, commands: make(chan []byte, 32), watchers: map[chan serverEvent]struct{}{}}
	tv.state = remoteState{DeviceID: deviceID, Name: cleanName(name), Screen: "home", UpdatedAt: h.now().UnixMilli()}
	if old != nil {
		close(old.commands)
		tv.watchers = old.watchers
		tv.state = old.state
		if n := cleanName(name); n != "" {
			tv.state.Name = n
		}
	}
	if standby {
		tv.state = remoteState{DeviceID: deviceID, Name: tv.state.Name, Screen: remoteStandby, UpdatedAt: h.now().UnixMilli()}
	}
	tvs[deviceID] = tv
	h.emitLocked(tv)
	return tv.commands, tv.gen, true
}

func (h *remoteHub) disconnect(account, deviceID string, gen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tv := h.tvs[account][deviceID]
	if tv == nil || tv.gen != gen {
		return
	}
	delete(h.tvs[account], deviceID)
	if len(h.tvs[account]) == 0 {
		delete(h.tvs, account)
	}
	for ch := range tv.watchers {
		select {
		case ch <- serverEvent{"gone", []byte("{}")}:
		default:
		}
	}
}

func (h *remoteHub) publish(account string, st remoteState) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	tv := h.tvs[account][st.DeviceID]
	if tv == nil {
		return false
	}
	st.Name = cleanName(st.Name)
	if st.Name == "" {
		st.Name = tv.state.Name
	}
	if !remoteScreens[st.Screen] {
		st.Screen = tv.state.Screen
	}
	if st.Video != nil && (len(st.Video.URL) > remoteURLMax || len(st.Video.Thumbnail) > remoteURLMax) {
		st.Video = nil
	}
	if st.Video != nil {
		st.Video.Title = trimRunes(st.Video.Title, 300)
		st.Video.Channel = trimRunes(st.Video.Channel, 120)
	}
	st.UpdatedAt = h.now().UnixMilli()
	tv.state = st
	h.emitLocked(tv)
	return true
}

func trimRunes(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

func (h *remoteHub) emitLocked(tv *remoteTV) {
	b, _ := json.Marshal(tv.state)
	for ch := range tv.watchers {
		select {
		case ch <- serverEvent{"state", b}:
		default:
		}
	}
}

func (h *remoteHub) list(account string) []remoteState {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]remoteState, 0, len(h.tvs[account]))
	for _, tv := range h.tvs[account] {
		out = append(out, tv.state)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].DeviceID < out[j].DeviceID
	})
	return out
}

type sendResult int

const (
	sent sendResult = iota
	sendNoTV
	sendTooFast
)

func (h *remoteHub) send(account, deviceID string, c remoteCommand) sendResult {
	b, _ := json.Marshal(c)
	h.mu.Lock()
	defer h.mu.Unlock()
	tv := h.tvs[account][deviceID]
	if tv == nil {
		return sendNoTV
	}
	now := h.now()
	if now.Sub(tv.window) >= time.Second {
		tv.window, tv.sent = now, 0
	}
	if tv.sent >= h.perSec {
		return sendTooFast
	}
	tv.sent++
	select {
	case tv.commands <- b:
		return sent
	default:
		return sendTooFast
	}
}

func (h *remoteHub) watch(account, deviceID string) (chan serverEvent, []byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tv := h.tvs[account][deviceID]
	if tv == nil {
		return nil, nil, false
	}
	ch := make(chan serverEvent, 16)
	tv.watchers[ch] = struct{}{}
	b, _ := json.Marshal(tv.state)
	return ch, b, true
}

func (h *remoteHub) shutdown() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for account, tvs := range h.tvs {
		for _, tv := range tvs {
			close(tv.commands)
			for ch := range tv.watchers {
				select {
				case ch <- serverEvent{"gone", []byte("{}")}:
				default:
				}
			}
		}
		delete(h.tvs, account)
	}
}

func (h *remoteHub) unwatch(account, deviceID string, ch chan serverEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if tv := h.tvs[account][deviceID]; tv != nil {
		delete(tv.watchers, ch)
	}
}
