package api

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"
)

// A feed and the channel answers behind it live in memory, for as long as their user is likely to want them back: a
// daily visitor finds the feed where it was, someone who came once does not hold memory until the next restart.
// Dragonfly keeps the channel answers, so a forgotten feed is put together again without asking YouTube.

const (
	feedVisitDays    = 14
	feedDailyVisits  = 8
	feedSomeVisits   = 3
	feedDailyStay    = 48 * time.Hour
	feedSomeStay     = 12 * time.Hour
	feedAwayVideos   = 120_000
	feedRecallWait   = time.Second
	feedRecallPeriod = 20 * time.Millisecond
)

// feedStay is how long the feed of a user who left stays, from the days they watched something in the last two weeks.
func feedStay(days int) time.Duration {
	switch {
	case days >= feedDailyVisits:
		return feedDailyStay
	case days >= feedSomeVisits:
		return feedSomeStay
	}
	return 0
}

func (f *feeds) visitDays(user string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const day = 24 * time.Hour / time.Millisecond
	var days int
	err := f.s.DB.QueryRow(ctx, "SELECT COUNT(DISTINCT watched_at / $3::bigint) FROM history WHERE user_id = $1 AND watched_at > $2",
		user, time.Now().Add(-feedVisitDays*24*time.Hour).UnixMilli(), int64(day)).Scan(&days)
	if err != nil {
		slog.Warn("feed visits", "err", err)
	}
	return days
}

// leave settles how long the feed of a user who stopped asking stays. Nobody scrolls the generation before any more.
func (f *feeds) leave(user string, days int, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, back := f.touched[user]; back {
		return
	}
	delete(f.previous, user)
	f.stay[user] = now.Add(feedStay(days))
}

// forget drops the feeds whose time is over, then the ones closest to it while those left take too much room.
func (f *feeds) forget(now time.Time, room int) {
	type away struct {
		user   string
		until  time.Time
		videos int
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var left []away
	total := 0
	for user, snap := range f.current {
		if _, here := f.touched[user]; here {
			delete(f.stay, user)
			continue
		}
		if f.building[user] != nil {
			continue
		}
		until, settled := f.stay[user]
		if !settled {
			until = snap.builtAt.Add(f.activeWin)
		}
		left = append(left, away{user, until, len(snap.videos)})
		total += len(snap.videos)
	}
	slices.SortFunc(left, func(a, b away) int { return cmp.Compare(a.until.UnixNano(), b.until.UnixNano()) })
	for _, a := range left {
		if now.Before(a.until) && total <= room {
			break
		}
		delete(f.current, a.user)
		delete(f.previous, a.user)
		delete(f.stay, a.user)
		total -= a.videos
	}
}

// heldChannel is a channel answer in memory, with when a feed last read it.
type heldChannel struct {
	channelVideos
	used atomic.Int64
}

func holdChannel(cv channelVideos) *heldChannel {
	h := &heldChannel{channelVideos: cv}
	h.used.Store(time.Now().UnixNano())
	return h
}

func (f *feeds) held(url string) (*heldChannel, bool) {
	v, ok := f.channels.Load(url)
	if !ok {
		return nil, false
	}
	h := v.(*heldChannel)
	h.used.Store(time.Now().UnixNano())
	return h, true
}

// forgetChannels drops the answers no feed was built from lately.
func (f *feeds) forgetChannels(now time.Time) {
	before := now.Add(-max(f.activeWin, 2*f.freshness)).UnixNano()
	f.channels.Range(func(url, v any) bool {
		if v.(*heldChannel).used.Load() < before {
			f.channels.CompareAndDelete(url, v)
		}
		return true
	})
}

// await is the user's feed. One that is not in memory is put together from the kept answers, which takes a moment; nil
// when it needs channels nobody read yet.
func (f *feeds) await(ctx context.Context, user string) *feedSnapshot {
	f.mu.Lock()
	cur, built := f.current[user], f.building[user]
	f.mu.Unlock()
	if cur != nil {
		return cur
	}
	if built == nil {
		built = f.refresh(user)
	}
	ctx, cancel := context.WithTimeout(ctx, feedRecallWait)
	defer cancel()
	tick := time.NewTicker(feedRecallPeriod)
	defer tick.Stop()
	for over := false; !over; {
		select {
		case <-built:
			over = true
		case <-ctx.Done():
			over = true
		case <-tick.C:
			f.mu.Lock()
			_, over = f.preparing[user]
			f.mu.Unlock()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current[user]
}
