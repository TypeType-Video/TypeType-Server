package sabr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"
)

func mp4Box(kind string, body ...[]byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, 0)
	out = append(out, kind...)
	for _, b := range body {
		out = append(out, b...)
	}
	binary.BigEndian.PutUint32(out, uint32(len(out)))
	return out
}

func be32(v ...uint32) []byte {
	var out []byte
	for _, x := range v {
		out = binary.BigEndian.AppendUint32(out, x)
	}
	return out
}

// liveSegmentBytes is a self-initializing live DVR segment: ftyp and moov, an emsg, then one fragment of three
// samples of 1000 ticks at 1000 ticks per second.
func liveSegmentBytes(decode uint32) (seg []byte, initLen int) {
	init := append(mp4Box("ftyp", make([]byte, 16)), mp4Box("moov", mp4Box("trak", mp4Box("mdia",
		mp4Box("mdhd", be32(0, 0, 0, 1000, 0, 0)))))...)
	frag := mp4Box("moof", mp4Box("traf", mp4Box("tfhd", be32(0x20000, 1)), mp4Box("tfdt", be32(0, decode)),
		mp4Box("trun", be32(0x100, 3, 1000, 1000, 1000))))
	seg = append(append(append([]byte{}, init...), mp4Box("emsg", make([]byte, 12))...), frag...)
	return append(seg, mp4Box("mdat", make([]byte, 64))...), len(init)
}

func feedPostLive(t *testing.T, s *Session, parts func(b *bytes.Buffer)) {
	t.Helper()
	var b bytes.Buffer
	parts(&b)
	var cookie []byte
	var out roundResult
	if err := s.readUMP(bufio.NewReader(&b), s.info, &cookie, &out); err != nil {
		t.Fatal(err)
	}
}

func postLiveSegment(b *bytes.Buffer, id, seq int, data []byte) {
	var h pw
	h.varint(1, uint64(id))
	h.varint(3, 140)
	h.varint(9, uint64(seq))
	umpPart(b, 20, h.b)
	umpPart(b, 21, append([]byte{byte(id)}, data...))
	umpPart(b, 22, []byte{byte(id)})
}

func TestPostLiveSegmentsBringTheirOwnInit(t *testing.T) {
	s := liveSession()
	s.info = &Info{Broadcast: true, PostLive: true}
	first, initLen := liveSegmentBytes(0)
	second, _ := liveSegmentBytes(3000)
	feedPostLive(t, s, func(b *bytes.Buffer) {
		var meta pw
		meta.varint(3, 1)
		meta.varint(4, 3000)
		umpPart(b, 31, meta.b)
		postLiveSegment(b, 0, 0, first)
		postLiveSegment(b, 1, 1, second)
	})
	init, ok := s.Init(context.Background(), 140, time.Millisecond)
	if !ok || !bytes.Equal(init, first[:initLen]) {
		t.Fatalf("init is %d bytes (ok=%v), want the %d bytes of ftyp and moov", len(init), ok, initLen)
	}
	for seq, want := range []int64{0, 3000} {
		seg, ok := s.Media(context.Background(), 140, seq, time.Millisecond)
		if !ok {
			t.Fatalf("segment %d missing", seq)
		}
		if string(seg.Data()[4:8]) != "moof" || seg.StartMs != want || seg.DurMs != 3000 {
			t.Fatalf("segment %d starts with %q at %d ms for %d ms, want moof at %d ms for 3000 ms",
				seq, seg.Data()[4:8], seg.StartMs, seg.DurMs, want)
		}
		seg.Release()
	}
	if s.tracks[audioTrack].endSeq != 1 {
		t.Fatalf("last segment %d, want the live head 1", s.tracks[audioTrack].endSeq)
	}
	if d := s.DurationMs(); d != 3000+liveSegmentMs {
		t.Fatalf("duration %d before the video track ends, want %d", d, 3000+liveSegmentMs)
	}
}

func TestPostLiveDropsWhatIsNotAFragment(t *testing.T) {
	s := liveSession()
	s.info = &Info{Broadcast: true, PostLive: true}
	feedPostLive(t, s, func(b *bytes.Buffer) { postLiveSegment(b, 0, 0, bytes.Repeat([]byte{7}, 64)) })
	if _, ok := s.Media(context.Background(), 140, 0, time.Millisecond); ok {
		t.Fatal("a segment without moof was kept")
	}
	if s.tracks[audioTrack].inited {
		t.Fatal("a segment without moof gave an init")
	}
}

func TestBufferedRunCountsTheSegmentEndingAtTheAnchor(t *testing.T) {
	tr := newTrack(&Format{Itag: 140})
	tr.segs[0] = &Segment{Seq: 0, StartMs: 0, DurMs: 325, done: true}
	if end, _, _ := tr.coveredFrom(325); end != 325 {
		t.Fatalf("covered to %d", end)
	}
	end, first, last, ok := tr.bufferedRun(325)
	if !ok || end != 325 || first != 0 || last != 0 {
		t.Fatalf("got end %d run %d-%d ok %v, want segment 0 reported", end, first, last, ok)
	}
	if _, _, _, ok := tr.bufferedRun(900); ok {
		t.Fatal("a point past the cache reported a run")
	}
}

func TestBroadcastURL(t *testing.T) {
	if !broadcastURL("https://r1.googlevideo.com/videoplayback?source=yt_live_broadcast&sabr=1") {
		t.Fatal("a live broadcast URL was not seen")
	}
	if broadcastURL("https://r1.googlevideo.com/videoplayback?source=youtube&sabr=1") {
		t.Fatal("a video URL was taken for a live broadcast")
	}
}

func TestPostLiveRequestNamesNoInitializedFormat(t *testing.T) {
	video, audio := &Format{Itag: 137}, &Format{Itag: 140}
	count := func(in *Info) int {
		n := 0
		fields(buildRequest(in, video, audio, [2]bool{true, true}, nil, 0, nil, false), func(num int, _ uint64, _ []byte) {
			if num == 2 {
				n++
			}
		})
		return n
	}
	if got := count(&Info{}); got != 2 {
		t.Fatalf("a video names %d initialized formats, want 2", got)
	}
	if got := count(&Info{Broadcast: true}); got != 0 {
		t.Fatalf("a live recording names %d initialized formats, want none", got)
	}
}
