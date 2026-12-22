package bilibili

import "sync"

const cidsPerGeneration = 4096

// cidMemory remembers the content id of the videos the lists showed. The stream request needs it, and the page
// request that gives it takes as long as the stream request itself: knowing it sends both at once. The oldest half
// goes when a generation is full.
type cidMemory struct {
	mu          sync.Mutex
	recent, old map[string]int64
}

func (m *cidMemory) get(bv string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cid := m.recent[bv]; cid > 0 {
		return cid
	}
	return m.old[bv]
}

func (m *cidMemory) put(bv string, cid int64) {
	if bv == "" || cid <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.recent == nil || len(m.recent) >= cidsPerGeneration {
		m.old, m.recent = m.recent, make(map[string]int64, 64)
	}
	m.recent[bv] = cid
}
