package api

import (
	"context"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

// fewShorts is under what popular Shorts complete the list.
const fewShorts = 100

// buildShorts puts the Shorts of the followed channels first, then those YouTube shows beside the videos the home page
// starts from.
func (p *recPools) buildShorts(ctx context.Context, pr *recommend.Profile, sig *signals, user string, svc int, intent recommend.Intent, full bool) (recommend.Pool, time.Duration) {
	if svc != 0 {
		return recommend.Pool{Subscriptions: []recommend.Video{}, Discovery: []recommend.Video{}, SourceByURL: map[string]recommend.Source{}}, poolTTL
	}
	asks, followed := 0, 60
	var feed []youtube.VideoItem
	if full {
		asks, followed = asksPerHome, 90
		feed, _ = p.s.shortsFeed(ctx, user)
	} else {
		feed, _ = p.s.cachedShorts(ctx, user)
	}
	var shorts []youtube.VideoItem
	for _, v := range append(feed[:len(feed):len(feed)], p.subscriptionVideos(user, 90, false)...) {
		if recommend.IsShort(v) && len(shorts) < followed {
			v.IsShortFormContent = true
			shorts = append(shorts, v)
		}
	}
	recent := p.subscriptionVideos(user, 240, false)
	seeds := recommend.Seeds(sig.starts, sig.favorites, recent, seedsPerHome, homeTurn(time.Now()))
	beside, near := p.s.neighboursOf(ctx, seeds, asks)
	if full {
		near = append(p.latestOf(ctx, recommend.WatchedChannels(sig.starts, pr.Subscriptions, watchedChannelsMax), svc, true), near...)
	}
	names := map[string]string{}
	for _, n := range append(near, beside...) {
		for _, v := range n.Videos {
			if v.UploaderName != "" {
				names[v.UploaderURL] = v.UploaderName
			}
		}
	}
	subs := recommend.DedupeShorts(tag(shorts, recommend.Subscription, 0), pr.Subscriptions)
	choose := func(popular []youtube.VideoItem) []recommend.Tagged {
		lists := [][]youtube.VideoItem{shorts, popular}
		for _, n := range near {
			lists = append(lists, n.Videos)
		}
		p.markWatched(ctx, pr, user, lists...)
		return recommend.DedupeShorts(namedFirst(recommend.DiscoverShorts(pr, sig.history, near, popular, discoveryPerHome, time.Now()), names), pr.Subscriptions)
	}
	disc := choose(nil)
	if len(subs)+len(disc) < fewShorts {
		disc = choose(p.s.popularShorts(ctx))
	}
	ttl := poolTTL
	if len(subs)+len(disc) < fewShorts {
		ttl = poorPoolTTL
	}
	return recommend.BuildPool(pr, subs, disc, intent, time.Now()), ttl
}

// namedFirst completes the channel names it can: YouTube shows Shorts beside a video without theirs, and a card with a
// name comes before one without.
func namedFirst(list []recommend.Tagged, names map[string]string) []recommend.Tagged {
	var named, unnamed []recommend.Tagged
	for _, t := range list {
		if t.Video.UploaderName == "" {
			t.Video.UploaderName = names[t.Video.UploaderURL]
		}
		if t.Video.UploaderName == "" {
			unnamed = append(unnamed, t)
		} else {
			named = append(named, t)
		}
	}
	return append(named, unnamed...)
}
