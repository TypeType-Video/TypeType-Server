package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/youtube"
)

const (
	feedChannelKey   = "feed:channel:v1:"
	feedChannelKept  = 4 * 24 * time.Hour
	feedLiveKept     = 30 * time.Minute
	feedQuietAfter   = 30 * 24 * time.Hour
	feedQuietWait    = time.Hour
	feedFirstWait    = 30 * time.Second
	feedPendingRetry = time.Minute
)

// channelVideos is the last answer of a channel tab; a failed one keeps the videos of the answer before and counts its
// failures in a row.
type channelVideos struct {
	videos   []youtube.VideoItem
	ok       bool
	at       time.Time
	refusals int
}

type storedChannel struct {
	At     int64               `json:"at"`
	Videos []youtube.VideoItem `json:"videos"`
}

// channelWait is how long an answer stays fresh. A tab with nothing new for a month is asked once an hour: most
// followed channels are asleep, and most never stream.
func (f *feeds) channelWait(cv channelVideos) time.Duration {
	if !cv.ok {
		return min(feedRefusalWait<<min(max(cv.refusals-1, 0), 10), f.freshness)
	}
	for _, v := range cv.videos {
		if v.IsLive || cv.at.UnixMilli()-videoStamp(v) < feedQuietAfter.Milliseconds() {
			return f.freshness
		}
	}
	return max(f.freshness, feedQuietWait)
}

// nextAsk is when a tab the feed could not refresh may be asked again, or the zero time when its answer is fresh.
func (f *feeds) nextAsk(cv channelVideos, now time.Time) time.Time {
	at := cv.at.Add(f.channelWait(cv))
	if !now.Before(at) {
		return now.Add(feedPendingRetry)
	}
	if cv.ok {
		return time.Time{}
	}
	return at
}

func (f *feeds) known(url string) channelVideos {
	if h, ok := f.held(url); ok {
		return h.channelVideos
	}
	return channelVideos{}
}

// recall reads the answers kept from before a restart, so a new server starts from them instead of asking every
// channel again.
func (f *feeds) recall(ctx context.Context, urls []string) {
	if f.s.Cache == nil {
		return
	}
	slots := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for _, u := range urls {
		if _, ok := f.held(u); ok {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			raw, ok, err := f.s.Cache.Get(ctx, feedChannelKey+u)
			if err != nil || !ok {
				return
			}
			if cv, ok := unpackChannel(raw); ok {
				settleVideos(u, cv.videos)
				f.channels.LoadOrStore(u, holdChannel(cv))
			}
		})
	}
	wg.Wait()
}

// settleVideos completes a tab's videos before feeds share them. A tab repeats the same channel and the same address on
// every video: one copy of each text is kept.
func settleVideos(tab string, videos []youtube.VideoItem) {
	channel, live := strings.CutSuffix(tab, "/streams")
	once := map[string]string{}
	share := func(text *string) {
		if kept, ok := once[*text]; ok {
			*text = kept
			return
		}
		once[*text] = *text
	}
	for i := range videos {
		v := &videos[i]
		v.IsLiveContent = v.IsLiveContent || live
		if v.UploaderURL == "" {
			v.UploaderURL = db.CanonicalChannelURL(channel)
		}
		for _, text := range []*string{&v.URL, &v.ID, &v.UploaderURL, &v.UploaderName, &v.UploaderAvatarURL, &v.StreamType, &v.UploadDate} {
			share(text)
		}
	}
}

// packers are reused: a new one allocates 1.2 MB of tables to write 2 KB.
var packers = sync.Pool{New: func() any { return gzip.NewWriter(nil) }}

func packChannel(cv channelVideos) (string, error) {
	var b bytes.Buffer
	z := packers.Get().(*gzip.Writer)
	defer packers.Put(z)
	z.Reset(&b)
	if err := json.NewEncoder(z).Encode(storedChannel{cv.at.UnixMilli(), cv.videos}); err != nil {
		return "", err
	}
	err := z.Close()
	return b.String(), err
}

// unpackChannel leaves out the lives of an answer too old to say they still run: the feed shows those first.
func unpackChannel(raw string) (channelVideos, bool) {
	z, err := gzip.NewReader(bytes.NewReader([]byte(raw)))
	if err != nil {
		return channelVideos{}, false
	}
	var st storedChannel
	if json.NewDecoder(z).Decode(&st) != nil {
		return channelVideos{}, false
	}
	cv := channelVideos{videos: st.Videos, ok: true, at: time.UnixMilli(st.At)}
	if time.Since(cv.at) > feedLiveKept {
		cv.videos = slices.DeleteFunc(cv.videos, func(v youtube.VideoItem) bool { return v.IsLive })
	}
	return cv, true
}

// askChannel asks YouTube for one tab and keeps the answer, unless another user just had it asked. It reports whether YouTube refused the server itself.
func (f *feeds) askChannel(url string) bool {
	if cv := f.known(url); time.Since(cv.at) < f.channelWait(cv) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ch, err := f.channel(ctx, url, "")
	if err != nil && refusedByYoutube(err) {
		slog.Warn("subscription channels on hold", "url", url, "err", err)
		return true
	}
	if err != nil {
		last := f.known(url)
		cv := channelVideos{videos: last.videos, at: time.Now(), refusals: last.refusals + 1}
		slog.Warn("subscription channel", "url", url, "refusals", cv.refusals, "err", err)
		f.channels.Store(url, holdChannel(cv))
		return false
	}
	settleVideos(url, ch.Videos)
	cv := channelVideos{videos: ch.Videos, ok: true, at: time.Now()}
	f.channels.Store(url, holdChannel(cv))
	if f.s.Cache != nil {
		if raw, err := packChannel(cv); err == nil {
			f.s.Cache.Set(ctx, feedChannelKey+url, raw, feedChannelKept)
		}
	}
	return false
}

// freshen has the line ask every tab whose answer is too old, and waits for it. What is left is asked behind the feed.
// A feed that is not in memory but whose channels are all known does not wait: it is built as it was, and the time
// returned, the one of its oldest answer, has it refreshed next.
func (f *feeds) freshen(ctx context.Context, user string, tabs []string, prev *feedSnapshot) time.Time {
	f.recall(ctx, tabs)
	var never, old []string
	for _, t := range tabs {
		cv := f.known(t)
		if time.Since(cv.at) < f.channelWait(cv) {
			continue
		}
		if cv.at.IsZero() {
			never = append(never, t)
		} else {
			old = append(old, t)
		}
	}
	if prev == nil && len(never) > 0 || prev != nil && len(prev.videos) == 0 {
		f.preparation(user, len(tabs)/2)
	}
	if len(never)+len(old) == 0 {
		return time.Time{}
	}
	answered := f.queue.put(user, append(never, old...))
	if prev == nil && len(never) == 0 {
		var oldest time.Time
		for _, t := range old {
			oldest = earliest(oldest, f.known(t).at)
		}
		return oldest
	}
	select {
	case <-answered:
	case <-time.After(feedFirstWait):
	case <-ctx.Done():
	}
	return time.Time{}
}
