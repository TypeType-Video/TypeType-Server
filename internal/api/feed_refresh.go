package api

import "time"

// feedRefusalWait is the wait before a refused channel is asked again; it doubles up to the freshness of the feed.
const feedRefusalWait = time.Minute

func (f *feeds) channelWait(cv channelVideos) time.Duration {
	if cv.ok {
		return f.freshness
	}
	return min(feedRefusalWait<<min(max(cv.refusals-1, 0), 10), f.freshness)
}

// retryAt is when a refused channel may be asked again, or the zero time when it answered.
func (f *feeds) retryAt(cv channelVideos) time.Time {
	if cv.ok {
		return time.Time{}
	}
	return cv.at.Add(f.channelWait(cv))
}

func earliest(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// due: a feed missing the latest videos of a refused channel is rebuilt as soon as that channel may be asked again,
// without waiting for its freshness. The channels that answered are read from memory.
func (f *feeds) due(c *feedSnapshot, now time.Time) bool {
	return now.Sub(time.UnixMilli(c.generatedAt)) > f.freshness || !c.retryAt.IsZero() && now.After(c.retryAt)
}

// publish makes snap the user's feed. One that lists the same videos keeps the generation, so a rebuild that found
// nothing new does not end the cursors of a user who is scrolling, nor look like news to a client.
func (f *feeds) publish(user string, prev, snap *feedSnapshot) {
	if prev != nil && sameFeed(prev, snap) {
		snap.generation = prev.generation
		f.current[user] = snap
		return
	}
	f.gen++
	snap.generation = f.gen
	if prev != nil {
		f.previous[user] = prev
	}
	f.current[user] = snap
}

func sameFeed(a, b *feedSnapshot) bool {
	if len(a.videos) != len(b.videos) {
		return false
	}
	for i := range a.videos {
		if feedKey(a.videos[i]) != feedKey(b.videos[i]) {
			return false
		}
	}
	return true
}
