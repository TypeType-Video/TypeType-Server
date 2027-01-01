package plugins

// API is the protocol version this server speaks. It also loads plugins built for API-1.
const API = 1

// Exported plugin functions. Each one reads a JSON request and writes a JSON Response.
const (
	FnInfo       = "info"
	FnResolveURL = "resolve_url"
	FnSearch     = "search"
	FnVideo      = "video"
	FnChannel    = "channel"
	FnComments   = "comments"
	FnTrending   = "trending"
	FnPlayback   = "playback"
	FnAudio      = "audio"
)

// Capabilities a manifest may declare; each one maps to the exported function of the same name.
var Capabilities = []string{FnSearch, FnVideo, FnChannel, FnComments, FnTrending, FnPlayback, FnAudio}

// serviceCapabilities make a plugin a service: it shows in the service picker and owns links.
var serviceCapabilities = []string{FnSearch, FnVideo, FnChannel, FnComments, FnTrending}

type Manifest struct {
	ID           string    `json:"id"`
	Version      string    `json:"version"`
	API          int       `json:"api"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	License      string    `json:"license"`
	Homepage     string    `json:"homepage,omitempty"`
	Capabilities []string  `json:"capabilities"`
	Network      Network   `json:"network"`
	Settings     []Setting `json:"settings,omitempty"`
	Account      *Account  `json:"account,omitempty"`
	Tests        []Test    `json:"tests,omitempty"`
}

// Network lists every host the plugin may reach. Each list holds host names, "*.example.org" wildcards, or
// "setting:<key>" to take the hosts from an admin setting. Media may also hold "*": any public host, which the admin
// sees as such before approving. Sockets are the hosts a plugin may hold a WebSocket open to, for a user who turned
// it on. Local holds "setting:<key>" only: addresses inside the server's network, which the admin types in and a
// plugin cannot know.
type Network struct {
	Fetch   []string `json:"fetch"`
	Media   []string `json:"media"`
	URLs    []string `json:"urls"`
	Sockets []string `json:"sockets,omitempty"`
	Local   []string `json:"local,omitempty"`
}

type Setting struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Default     any    `json:"default,omitempty"`
}

const (
	SettingString = "string"
	SettingList   = "list"
	SettingBool   = "bool"
	SettingSecret = "secret"
)

// Test is a request the server runs before it activates a plugin version. The call must succeed and, when
// NonEmpty is set, return at least one item.
type Test struct {
	Function string `json:"function"`
	Input    any    `json:"input"`
	NonEmpty bool   `json:"nonEmpty,omitempty"`
}

type URLRequest struct {
	URL  string `json:"url"`
	Page string `json:"page,omitempty"`
}

type SearchRequest struct {
	Query string `json:"query"`
	Page  string `json:"page,omitempty"`
}

type PageRequest struct {
	Page string `json:"page,omitempty"`
}

type Resolved struct {
	Kind string `json:"kind"`
}

const (
	KindVideo   = "video"
	KindChannel = "channel"
	KindUnknown = "unknown"
)

type VideoItem struct {
	URL               string `json:"url"`
	Title             string `json:"title"`
	ThumbnailURL      string `json:"thumbnailUrl,omitempty"`
	UploaderName      string `json:"uploaderName,omitempty"`
	UploaderURL       string `json:"uploaderUrl,omitempty"`
	UploaderAvatarURL string `json:"uploaderAvatarUrl,omitempty"`
	DurationSeconds   int64  `json:"durationSeconds,omitempty"`
	ViewCount         int64  `json:"viewCount,omitempty"`
	PublishedAt       int64  `json:"publishedAt,omitempty"`
	IsLive            bool   `json:"isLive,omitempty"`
	ShortDescription  string `json:"shortDescription,omitempty"`
}

type ChannelItem struct {
	URL             string `json:"url"`
	Name            string `json:"name"`
	AvatarURL       string `json:"avatarUrl,omitempty"`
	Description     string `json:"description,omitempty"`
	SubscriberCount int64  `json:"subscriberCount,omitempty"`
	Verified        bool   `json:"verified,omitempty"`
}

type SearchPage struct {
	Items    []VideoItem   `json:"items"`
	Channels []ChannelItem `json:"channels,omitempty"`
	NextPage string        `json:"nextPage,omitempty"`
}

type VideoPage struct {
	Items    []VideoItem `json:"items"`
	NextPage string      `json:"nextPage,omitempty"`
}

type Video struct {
	VideoItem
	Description  string      `json:"description,omitempty"`
	LikeCount    int64       `json:"likeCount,omitempty"`
	DislikeCount int64       `json:"dislikeCount,omitempty"`
	Tags         []string    `json:"tags,omitempty"`
	Category     string      `json:"category,omitempty"`
	License      string      `json:"license,omitempty"`
	Streams      Streams     `json:"streams"`
	Subtitles    []Subtitle  `json:"subtitles,omitempty"`
	Related      []VideoItem `json:"related,omitempty"`
}

// Streams holds at least one playable source: an HLS or DASH manifest, or files.
type Streams struct {
	HLS   string       `json:"hls,omitempty"`
	DASH  string       `json:"dash,omitempty"`
	Files []StreamFile `json:"files,omitempty"`
}

type StreamFile struct {
	URL           string `json:"url"`
	MimeType      string `json:"mimeType"`
	Kind          string `json:"kind"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	Fps           int    `json:"fps,omitempty"`
	Bitrate       int64  `json:"bitrate,omitempty"`
	Codec         string `json:"codec,omitempty"`
	ContentLength int64  `json:"contentLength,omitempty"`
	Language      string `json:"language,omitempty"`
}

const (
	FileMuxed = "muxed"
	FileVideo = "video"
	FileAudio = "audio"
)

type Subtitle struct {
	URL           string `json:"url"`
	Language      string `json:"language"`
	Name          string `json:"name,omitempty"`
	MimeType      string `json:"mimeType"`
	AutoGenerated bool   `json:"autoGenerated,omitempty"`
}

type Channel struct {
	ChannelItem
	BannerURL string      `json:"bannerUrl,omitempty"`
	Videos    []VideoItem `json:"videos"`
	NextPage  string      `json:"nextPage,omitempty"`
}

type Comment struct {
	ID              string `json:"id"`
	AuthorName      string `json:"authorName"`
	AuthorURL       string `json:"authorUrl,omitempty"`
	AuthorAvatarURL string `json:"authorAvatarUrl,omitempty"`
	Text            string `json:"text"`
	LikeCount       int64  `json:"likeCount,omitempty"`
	PublishedAt     int64  `json:"publishedAt,omitempty"`
	ReplyCount      int    `json:"replyCount,omitempty"`
	Pinned          bool   `json:"pinned,omitempty"`
}

type CommentPage struct {
	Comments []Comment `json:"comments"`
	NextPage string    `json:"nextPage,omitempty"`
	Disabled bool      `json:"disabled,omitempty"`
}

// Response is what every exported function writes: exactly one of Ok and Error.
type Response[T any] struct {
	Ok    *T            `json:"ok,omitempty"`
	Error *PluginReport `json:"error,omitempty"`
}

// PluginReport is how a plugin reports a failure: one code from the fixed list, and a detail only admins see.
type PluginReport struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

const (
	ReportNotFound    = "not_found"
	ReportBlocked     = "blocked"
	ReportUnavailable = "unavailable"
	ReportBadInput    = "bad_input"
	ReportUnsupported = "unsupported"
)

type FetchRequest struct {
	Method  string            `json:"method,omitempty"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	// BodyBase64 is a body that is not text, in place of Body.
	BodyBase64 string `json:"bodyBase64,omitempty"`
	// Form is a multipart/form-data body, in place of Body, for a local address only.
	Form []FormField `json:"form,omitempty"`
	// TimeoutMs shortens the 10 s limit, so a plugin asking several sources at once can drop a slow one.
	TimeoutMs int `json:"timeoutMs,omitempty"`
}

type FetchResponse struct {
	Status  int               `json:"status,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Error   *PluginReport     `json:"error,omitempty"`
}

type KVSet struct {
	Key        string `json:"key"`
	Value      string `json:"value"`
	TTLSeconds int    `json:"ttlSeconds,omitempty"`
}
