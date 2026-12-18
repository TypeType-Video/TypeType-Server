package sabr

import "testing"

func TestMemoryStatsCountsSessionsPreparedAndBytes(t *testing.T) {
	st := NewStore(Options{})
	heldSession(st, "a", 0, 3<<20)
	b := heldSession(st, "b", 0, 1<<20)
	st.Remember("u|b", b, 0)
	m := st.MemoryStats()
	if m.Sessions != 2 || m.Prepared != 1 || m.SessionBytes != 4<<20 {
		t.Fatalf("stats = %+v", m)
	}
}
