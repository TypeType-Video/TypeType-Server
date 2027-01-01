package plugins

// Functions the server calls on a plugin for one user who turned it on. Each request carries that user's Account.
const (
	FnSocketMessage = "socket_message"
	FnTimer         = "timer"
)

// Account declares what each user gives the plugin when they turn it on for themselves: settings, and secrets the
// server stores encrypted and hands to this plugin only. History asks to read their watch history.
type Account struct {
	Settings []Setting `json:"settings,omitempty"`
	History  bool      `json:"history,omitempty"`
}

// AccountRef is the user a call is for. ID is opaque and stable for this plugin, and no other plugin sees the same
// value; the plugin never learns who the user is on the server.
type AccountRef struct {
	ID       string            `json:"id"`
	Settings map[string]string `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
}

// PlaybackEvent is what the user plays now, as their apps report it. State is playing, paused or stopped; a stopped
// event carries no video. Session is one of their apps, from the moment it starts playing until it stops: two
// devices playing at once have two sessions.
type PlaybackEvent struct {
	Session     string  `json:"session,omitempty"`
	State       string  `json:"state"`
	VideoURL    string  `json:"videoUrl,omitempty"`
	Title       string  `json:"title,omitempty"`
	ChannelName string  `json:"channelName,omitempty"`
	ChannelURL  string  `json:"channelUrl,omitempty"`
	Thumbnail   string  `json:"thumbnailUrl,omitempty"`
	PositionMs  int64   `json:"positionMs,omitempty"`
	DurationMs  int64   `json:"durationMs,omitempty"`
	IsLive      bool    `json:"isLive,omitempty"`
	Speed       float64 `json:"speed,omitempty"`
	At          int64   `json:"at"`
}

const (
	StatePlaying = "playing"
	StatePaused  = "paused"
	StateStopped = "stopped"
)

type PlaybackRequest struct {
	Account AccountRef    `json:"account"`
	Event   PlaybackEvent `json:"event"`
}

// SocketMessage is one text frame from a socket the plugin opened for this user, or the news that it closed.
// TooLarge replaces a frame over the size limit, Dropped counts the frames skipped by the rate limit since the last
// one delivered.
type SocketMessage struct {
	Account  AccountRef `json:"account"`
	Socket   string     `json:"socket"`
	Text     string     `json:"text,omitempty"`
	TooLarge bool       `json:"tooLarge,omitempty"`
	Dropped  int        `json:"dropped,omitempty"`
	Closed   bool       `json:"closed,omitempty"`
	Reason   string     `json:"reason,omitempty"`
}

type TimerRequest struct {
	Account AccountRef `json:"account"`
	Timer   string     `json:"timer"`
}

// Host requests a plugin sends while it runs for a user; sockets and timers always belong to that user.
type SocketOpen struct {
	ID      string            `json:"id"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

type SocketSend struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Handle names one of the user's sockets or timers.
type Handle struct {
	ID string `json:"id"`
}

type TimerSet struct {
	ID      string `json:"id"`
	DelayMs int    `json:"delayMs"`
}

// HostResult answers a socket or timer request: ok, or the reason it was refused.
type HostResult struct {
	Ok    bool          `json:"ok"`
	Error *PluginReport `json:"error,omitempty"`
}
