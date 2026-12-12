package sabr

import (
	"bytes"
	"context"
	"testing"
	"time"
)

const liveStart = uint64(22_321_208_333)

func runningLive() *Session {
	s := liveSession()
	s.info = &Info{Broadcast: true}
	for _, t := range s.tracks {
		t.gapMs = liveGapMs
	}
	s.atEdge = true
	return s
}

// liveHead is YouTube's live metadata: the newest segment, when it starts, and the seekable range in nanoseconds.
func liveHead(seq int, startMs uint64) []byte {
	var p pw
	p.varint(3, uint64(seq))
	p.varint(4, startMs)
	p.varint(12, (startMs-43_200_000)*1_000_000)
	p.varint(13, 1_000_000_000)
	p.varint(14, (startMs-20_000)*1_000_000)
	p.varint(15, 1_000_000_000)
	return p.b
}

func TestLiveStartsWhereYoutubeSeeks(t *testing.T) {
	s := runningLive()
	if s.Live() != nil {
		t.Fatal("a live was described before YouTube told where its head is")
	}
	var seek pw
	seek.varint(1, liveStart*1_000_000)
	seek.varint(2, 1_000_000_000)
	seek.varint(3, seekToHead)
	s.noteLiveHead(liveHead(4463832, liveStart+20_000), false)
	s.noteServerSeek(seek.b)
	if got := s.StartMs(0); got != int64(liveStart) {
		t.Fatalf("started at %d, want %d: nanoseconds must not overflow", got, liveStart)
	}
	if got := s.StartMs(5000); got != 5000 {
		t.Fatalf("a chosen start became %d", got)
	}
	live := s.Live()
	if live == nil || !live.Active || !live.AtLiveEdge || live.HeadSequence != 4463832 || live.TargetLatencyMs != 5_000 ||
		live.SeekableStartMs != int64(liveStart)+20_000-43_200_000 || live.SeekableEndMs != int64(liveStart)+5_000 {
		t.Fatalf("unexpected live window %+v", live)
	}
	s.noteServerSeek(seek.b)
	s.playerMs = 7
	if s.noteServerSeek(seek.b); s.playerMs != 7 {
		t.Fatal("a later seek moved a live that already started")
	}
}

func TestLivePlaysOverAMissingFrame(t *testing.T) {
	tr := &track{f: &Format{}, gapMs: liveGapMs, segs: map[int]*Segment{
		1: {Seq: 1, StartMs: 0, DurMs: 4966, done: true}, 2: {Seq: 2, StartMs: 5000, DurMs: 4966, done: true}}}
	if got := tr.covering(4966); got == nil || got.Seq != 2 {
		t.Fatalf("after the hole: got %+v, want segment 2", got)
	}
	if got := tr.covering(4900); got == nil || got.Seq != 1 {
		t.Fatalf("before the hole: got %+v, want segment 1", got)
	}
	tr.gapMs = 0
	if got := tr.covering(4966); got != nil {
		t.Fatalf("a video has no such hole, got segment %d", got.Seq)
	}
}

func TestLiveSeekIntoAHoleAsksForTheNextSegment(t *testing.T) {
	tr := &track{f: &Format{}, gapMs: liveGapMs, segs: map[int]*Segment{7: {Seq: 7, StartMs: 58_200, DurMs: 5033, done: true}}}
	if end, first, last, ok := tr.bufferedRun(63_266); !ok || end != 63_233 || first != 7 || last != 7 {
		t.Fatalf("in the hole: end %d, segments %d-%d, ok %v, want segment 7 reported up to 63233", end, first, last, ok)
	}
	if _, _, _, ok := tr.bufferedRun(64_000); ok {
		t.Fatal("a segment far behind was reported as playing")
	}
}

func TestSessionStopsAskingAfterEmptyAnswers(t *testing.T) {
	empty := answer(200, "", 0)
	s, tr := hedgeSession(t, empty, empty)
	s.info = &Info{BaseURL: hedgeTestURL}
	s.Video, s.Audio = &Format{Itag: 313}, &Format{Itag: 140}
	s.tracks[videoTrack], s.tracks[audioTrack] = newTrack(s.Video), newTrack(s.Audio)
	s.changed, s.wake = make(chan struct{}), make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.run(ctx)
	if s.failKind != FailUpstreamRefused || len(tr.seen()) != maxEmpty {
		t.Fatalf("failure %q after %d requests, want %q after %d", s.failKind, len(tr.seen()), FailUpstreamRefused, maxEmpty)
	}
}

func TestLiveIsOverOnceItStaysSilent(t *testing.T) {
	s := runningLive()
	s.noteLiveHead(liveHead(9, 45_000_000), false)
	s.tracks[audioTrack].segs[9] = &Segment{Seq: 9, StartMs: 45_000_000, DurMs: 5000, done: true}
	if s.waitsForHeadLocked(s.info, 44_000_000) {
		t.Fatal("a segment that exists was waited for as if it did not")
	}
	if !s.waitsForHeadLocked(s.info, 45_005_000) || !s.Live().Active {
		t.Fatal("the live should wait for its next segment")
	}
	s.liveHeadAt = time.Now().Add(-liveOverAfter - time.Second)
	s.waitsForHeadLocked(s.info, 45_005_000)
	if s.Live().Active || !s.tracks[audioTrack].atEnd(45_005_000) {
		t.Fatal("a silent live should end at its last segment")
	}
}

func TestLiveReadsWebmSegments(t *testing.T) {
	header := []byte("\x1a\x45\xdf\xa3\x81\x00" + "\x18\x53\x80\x67\x01\xff\xff\xff\xff\xff\xff\xff" +
		"\x15\x49\xa9\x66\x87\x2a\xd7\xb1\x83\x0f\x42\x40" + "\x16\x54\xae\x6b\x8a\xae\x88\x23\xe3\x83\x84\x01\xfc\xa0\x55")
	media := []byte("\x1f\x43\xb6\x75\x01\xff\xff\xff\xff\xff\xff\xff" + "\xe7\x82\x13\x88" +
		"\xa3\x85\x81\x00\x00\x80\x01" + "\xa3\x85\x81\x03\xe8\x80\x02")
	s := runningLive()
	feedPostLive(t, s, func(b *bytes.Buffer) { postLiveSegment(b, 0, 3, append(append([]byte{}, header...), media...)) })
	if init, ok := s.Init(context.Background(), 140, time.Millisecond); !ok || !bytes.Equal(init, header) {
		t.Fatalf("init %x, want the header %x", init, header)
	}
	seg, ok := s.Media(context.Background(), 140, 3, time.Millisecond)
	if !ok || !bytes.Equal(seg.Data(), media) || seg.StartMs != 5000 || seg.DurMs != 1033 {
		t.Fatalf("segment %+v ok=%v", seg, ok)
	}
}
