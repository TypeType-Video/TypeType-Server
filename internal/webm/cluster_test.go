package webm

import "testing"

func el(id uint32, body ...[]byte) []byte {
	out := idBytes(id)
	n := 0
	for _, b := range body {
		n += len(b)
	}
	out = append(out, 0x10|byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	for _, b := range body {
		out = append(out, b...)
	}
	return out
}

func open(id uint32, body ...[]byte) []byte {
	out := append(idBytes(id), 0x01, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff)
	for _, b := range body {
		out = append(out, b...)
	}
	return out
}

func idBytes(id uint32) []byte {
	var out []byte
	for shift := 24; shift >= 0; shift -= 8 {
		if b := byte(id >> shift); b != 0 || len(out) > 0 {
			out = append(out, b)
		}
	}
	return out
}

func uintBody(v uint64) []byte {
	out := make([]byte, 8)
	for i := range out {
		out[i] = byte(v >> (56 - 8*i))
	}
	return out
}

func block(rel uint16) []byte {
	return el(idSimpleBlock, []byte{0x81, byte(rel >> 8), byte(rel), 0x80, 1, 2, 3})
}

func segment(base uint64, rels ...uint16) ([]byte, int) {
	header := append(el(idInfo, el(idTimestampScale, uintBody(1_000_000))),
		el(idTracks, el(idTrackEntry, el(idDefaultDuration, uintBody(33_333_333))))...)
	media := [][]byte{el(idTimestamp, uintBody(base))}
	for _, r := range rels {
		media = append(media, block(r))
	}
	head := append(el(idEBML, []byte{1, 2, 3}), open(idSegment, header)...)
	return append(head, open(idCluster, media...)...), len(head)
}

func TestFirstClusterTimesALiveSegment(t *testing.T) {
	b, at := segment(22321228333, 0, 34, 4967)
	c, ok := FirstCluster(b)
	if !ok || c.At != at || c.StartMs != 22321228333 || c.EndMs != 22321233333 {
		t.Fatalf("got %+v %v, want the cluster at %d lasting 5000 ms", c, ok, at)
	}
}

func TestFirstClusterRefusesWhatIsNotASegment(t *testing.T) {
	whole, at := segment(1000, 0, 40)
	empty, _ := segment(1000)
	for name, b := range map[string][]byte{"nothing": nil, "an mp4": []byte("\x00\x00\x00\x18ftypiso6mp41"),
		"a header alone": whole[:at], "a cut block": whole[:len(whole)-2], "a cluster without frames": empty} {
		if c, ok := FirstCluster(b); ok {
			t.Fatalf("%s was read as %+v", name, c)
		}
	}
}

func TestFirstClusterSurvivesEveryCut(t *testing.T) {
	b, _ := segment(1000, 0, 40, 80)
	for n := range b {
		FirstCluster(b[:n])
	}
}
