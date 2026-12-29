package api

import (
	"context"
	"hash/fnv"
	"slices"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
)

// shortsMemoryMost is well above what the largest title models need.
const shortsMemoryMost = 16 << 10

// leftOut sums up what the person keeps from the recommender. False means that viewings must be forgotten after a while,
// which a memory cannot do.
func leftOut(st recommender.Settings) (uint32, bool) {
	if len(st.RetentionDays) > 0 {
		return 0, false
	}
	refs := slices.Concat(st.ExcludedItems, st.IgnoredSignals)
	if len(refs) == 0 {
		return 0, true
	}
	slices.Sort(refs)
	h := fnv.New32a()
	for _, ref := range refs {
		h.Write([]byte(ref + "\n"))
	}
	return h.Sum32(), true
}

// memory is what the recommender kept of this person, when it still may.
func (g *shortsGuide) memory(taste *recommend.ShortsTaste) string {
	without, may := leftOut(g.settings)
	if m := taste.Memory; m != nil && may && m.Without == without {
		return m.Kept
	}
	return ""
}

// remember keeps what the recommender answered, and lets go of a memory it may no longer have.
func (g *shortsGuide) remember(ctx context.Context, taste *recommend.ShortsTaste, kept string) {
	without, may := leftOut(g.settings)
	if !may || len(kept) > shortsMemoryMost {
		kept = ""
	}
	stale := taste.Memory != nil && g.memory(taste) == ""
	if kept == "" && !stale {
		return
	}
	_, err := g.s.changeShortsTaste(ctx, g.user, time.Now().UnixMilli(), func(t *recommend.ShortsTaste) bool {
		// Forgotten by the person while the recommender was choosing.
		if t.Turn == 0 {
			return false
		}
		t.Memory = nil
		if kept != "" {
			t.Memory = &recommend.ShortsMemory{Kept: kept, Without: without}
		}
		return true
	})
	if err != nil {
		g.s.Log.Warn("shorts memory write", "err", err)
	}
}
