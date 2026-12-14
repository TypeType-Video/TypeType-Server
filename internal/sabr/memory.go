package sabr

// MemoryStats is what the store holds: sessions, those of them asleep, prepared ones still waiting for a create, the media bytes of
// all sessions, the bytes in media mappings and in the spare mappings kept for reuse.
type MemoryStats struct {
	Sessions, Asleep, Prepared            int
	SessionBytes, MappedBytes, SpareBytes int64
}

func (st *Store) MemoryStats() MemoryStats {
	st.mu.Lock()
	all := make([]*Session, 0, len(st.sessions))
	for _, s := range st.sessions {
		all = append(all, s)
	}
	out := MemoryStats{Sessions: len(all), Prepared: len(st.prewarm)}
	st.mu.Unlock()
	for _, s := range all {
		s.mu.Lock()
		out.SessionBytes += s.bytes
		if s.asleep {
			out.Asleep++
		}
		s.mu.Unlock()
	}
	out.MappedBytes = mappedBytes.Load()
	out.SpareBytes = spareMappedBytes()
	return out
}
