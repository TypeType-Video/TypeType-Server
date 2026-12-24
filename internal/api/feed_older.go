package api

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

// A tab answers with its newest videos, a page of about thirty. When the administrator keeps more per channel, the pages
// after it are read once, behind every feed, and stay: a refresh only asks for the first page and puts it on top.

// kept is how many videos of a tab the feed holds.
func (f *feeds) kept(ctx context.Context) int {
	if f.s == nil || f.s.Admin == nil {
		return store.FeedVideosPerPage
	}
	st, err := f.s.Admin.Get(ctx)
	if err != nil {
		return store.FeedVideosPerPage
	}
	return st.SubscriptionVideosPerChannel
}

func (cv channelVideos) room(kept int) bool { return kept-len(cv.videos) >= store.FeedVideosPerPage }

// lacksOlder is false for a channel with fewer videos than asked: its last page has no next.
func (cv channelVideos) lacksOlder(kept int) bool {
	return cv.next != "" && len(cv.videos) > 0 && cv.room(kept)
}

// refreshed puts a new first page on top of the older videos kept from last. A video that left the first page without
// being pushed down was removed by its channel. A first page with nothing in common leaves a gap: the older ones go.
func refreshed(last channelVideos, page []youtube.VideoItem, next string, kept int) channelVideos {
	cv := channelVideos{videos: page, next: next, ok: true, at: time.Now()}
	if kept <= store.FeedVideosPerPage {
		return cv
	}
	fresh := make(map[string]bool, len(page))
	for _, v := range page {
		fresh[feedKey(v)] = true
	}
	common := -1
	for i, v := range last.videos {
		if fresh[feedKey(v)] {
			common = i
		}
	}
	if common < 0 {
		return cv
	}
	older := slices.DeleteFunc(slices.Clone(last.videos[common+1:]), func(v youtube.VideoItem) bool { return v.IsLive })
	if len(older) == 0 {
		return cv
	}
	cv.videos, cv.next, cv.cut = slices.Concat(page, older), last.next, last.cut
	if cv.cut && cv.room(kept) {
		cv.next, cv.cut = next, false
	}
	return cv.trimmed(max(kept, len(page)))
}

// followed adds the page after the videos already kept.
func (cv channelVideos) followed(page []youtube.VideoItem, next string, kept int) channelVideos {
	have := make(map[string]bool, len(cv.videos))
	for _, v := range cv.videos {
		have[feedKey(v)] = true
	}
	page = slices.DeleteFunc(page, func(v youtube.VideoItem) bool { return v.IsLive || have[feedKey(v)] })
	cv.videos, cv.next = slices.Concat(cv.videos, page), next
	return cv.trimmed(max(kept, len(cv.videos)-len(page)))
}

// trimmed marks a shortened list as cut: its next page no longer follows its last video.
func (cv channelVideos) trimmed(most int) channelVideos {
	if len(cv.videos) > most {
		cv.videos, cv.next, cv.cut = slices.Clone(cv.videos[:most]), "", true
	}
	return cv
}

// askOlder reads one more page of a tab, and has the line come back for the one after.
func (f *feeds) askOlder(tab string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	kept, asked := f.kept(ctx), f.known(tab)
	if !asked.lacksOlder(kept) {
		return false
	}
	ch, err := f.channel(ctx, tab, asked.next)
	if err != nil && refusedByYoutube(err) {
		slog.Warn("older subscription videos on hold", "url", tab, "err", err)
		return true
	}
	f.storing.Lock()
	defer f.storing.Unlock()
	cv := f.known(tab)
	if cv.next != asked.next {
		return false
	}
	if err != nil {
		slog.Warn("older subscription videos", "url", tab, "err", err)
		cv.next, cv.cut = "", true
		f.keep(ctx, tab, cv)
		return false
	}
	settleVideos(tab, ch.Videos)
	next := ""
	if ch.NextPage != nil && *ch.NextPage != asked.next {
		next = *ch.NextPage
	}
	cv = cv.followed(ch.Videos, next, kept)
	f.keep(ctx, tab, cv)
	if cv.lacksOlder(kept) {
		f.queue.later(tab)
	}
	return false
}

// keep holds an answer in memory and in the cache, for the next restart.
func (f *feeds) keep(ctx context.Context, tab string, cv channelVideos) {
	f.channels.Store(tab, holdChannel(cv))
	if f.s.Cache == nil || !cv.ok {
		return
	}
	if raw, err := packChannel(cv); err == nil {
		f.s.Cache.Set(ctx, feedChannelKey+tab, raw, feedChannelKept)
	}
}

// deepen has the pages missing under the user's tabs read when the line is free, and returns how many videos of a tab
// the feed is built for.
func (f *feeds) deepen(ctx context.Context, tabs []string) int {
	kept := f.kept(ctx)
	if kept <= store.FeedVideosPerPage {
		return kept
	}
	for _, t := range tabs {
		if f.known(t).lacksOlder(kept) {
			f.queue.later(t)
		}
	}
	return kept
}

// raised says the administrator asked for more since the feed was built: its rebuild has the older pages read.
func (f *feeds) raised(c *feedSnapshot) bool {
	return c.kept > 0 && c.kept < f.kept(context.Background())
}
