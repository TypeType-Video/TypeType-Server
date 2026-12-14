package sabr

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func sleepStore(f *fakeYoutube) *Store {
	return NewStore(Options{TokenURL: f.URL, Idle: 4 * time.Minute, BudgetBytes: 512 << 20})
}

func fallsAsleep(t *testing.T, st *Store, s *Session, silent time.Duration) {
	t.Helper()
	s.mu.Lock()
	s.lastUsed = time.Now().Add(-silent)
	s.mu.Unlock()
	st.sweepOnce()
	if st.Lookup(s.ID) != s {
		t.Fatal("a paused session was forgotten")
	}
	if s.heldBytes() != 0 || !s.asleep {
		t.Fatalf("the session still holds %d bytes, asleep %v", s.heldBytes(), s.asleep)
	}
}

func TestAPausedSessionSleepsThenPlaysOn(t *testing.T) {
	f := newFakeYoutube(t)
	st := sleepStore(f)
	s := f.playOn(t, st, 60_000)
	fallsAsleep(t, st, s, 30*time.Minute)
	_, before, _ := f.counts()
	time.Sleep(1200 * time.Millisecond)
	if _, after, _ := f.counts(); after != before {
		t.Fatal("a sleeping session still asks YouTube")
	}
	if !plays(s, 60_000) {
		t.Fatalf("the session did not resume: %q %q", s.failKind, s.failMsg)
	}
	if init, ok := s.Init(context.Background(), 248, time.Second); !ok || len(init) == 0 {
		t.Fatal("the init did not come back")
	}
	if minted, _, _ := f.counts(); minted != 1 || s.Generation() != 0 {
		t.Fatalf("a still valid playback info was asked again (%d times), generation %d", minted, s.Generation())
	}
}

func TestASleepingSessionStillServesTheSegmentsItAnnounced(t *testing.T) {
	f := newFakeYoutube(t)
	st := sleepStore(f)
	s := f.playOn(t, st, 60_000)
	fallsAsleep(t, st, s, time.Hour)
	for _, seq := range []int{15, 14, 13} {
		seg, ok := s.Media(context.Background(), 248, seq, 3*time.Second)
		if !ok || seg.Seq != seq || seg.StartMs != int64(seq-1)*fakeSegmentMs {
			t.Fatalf("segment %d after the sleep: %+v, ok %v", seq, seg, ok)
		}
		seg.Release()
	}
}

func TestASeekWakesASleepingSession(t *testing.T) {
	f := newFakeYoutube(t)
	st := sleepStore(f)
	s := f.playOn(t, st, 0)
	fallsAsleep(t, st, s, time.Hour)
	if s.SeekTo(300_000, false); !plays(s, 300_000) {
		t.Fatalf("the seek did not play: %q %q", s.failKind, s.failMsg)
	}
}

func TestResumingRenewsAnInfoTheServerNoLongerUses(t *testing.T) {
	for name, change := range map[string]func(*fakeYoutube, *Store){
		"the exit changed": func(f *fakeYoutube, st *Store) {
			f.set(func() { f.exit++ })
			st.Token().Forget()
		},
		"the URL expired": func(f *fakeYoutube, st *Store) {
			f.set(func() { f.exit++ })
			st.token.cache["video"].info.Expires = time.Now().Add(-time.Minute)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeYoutube(t)
			st := sleepStore(f)
			st.SetOnHold(func(reason, _ string, _ int64) { t.Errorf("resuming reported YouTube trouble: %s", reason) })
			s := f.playOn(t, st, 60_000)
			fallsAsleep(t, st, s, time.Hour)
			change(f, st)
			if !plays(s, 60_000) {
				t.Fatalf("the session did not resume: %q %q", s.failKind, s.failMsg)
			}
			if minted, _, refused := f.counts(); minted != 2 || refused != 0 {
				t.Fatalf("%d infos asked, %d requests refused, want 2 and 0", minted, refused)
			}
		})
	}
}

func TestASessionThatCannotResumeAsksForANewOneWithoutBlamingYoutube(t *testing.T) {
	for name, change := range map[string]func(*fakeYoutube){
		"no info":     func(f *fakeYoutube) { f.down = true },
		"other files": func(f *fakeYoutube) { f.lmt++ },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeYoutube(t)
			st := sleepStore(f)
			st.SetOnHold(func(reason, _ string, _ int64) { t.Errorf("resuming reported YouTube trouble: %s", reason) })
			s := f.playOn(t, st, 60_000)
			fallsAsleep(t, st, s, time.Hour)
			f.set(func() { change(f) })
			st.Token().Forget()
			if plays(s, 60_000) {
				t.Fatal("the session resumed on another file")
			}
			if kind, _ := s.Failure(); kind != FailSessionChanged {
				t.Fatalf("failure %q, want %q", kind, FailSessionChanged)
			}
			time.Sleep(50 * time.Millisecond)
		})
	}
}

func TestASignedInSessionResumesFromItsOwnSource(t *testing.T) {
	f := newFakeYoutube(t)
	st := sleepStore(f)
	s := f.playOn(t, st, 60_000)
	asked := 0
	own := s.info
	s.ResumeWith(func(context.Context) (*Info, error) { asked++; return own, nil })
	fallsAsleep(t, st, s, time.Hour)
	st.Token().Forget()
	if !plays(s, 60_000) || asked != 1 {
		t.Fatalf("resumed from the shared session, own source asked %d times", asked)
	}
	if minted, _, _ := f.counts(); minted != 1 {
		t.Fatal("the shared token session was asked for an account's video")
	}
}

func TestALiveDoesNotEndBecauseItsViewerPaused(t *testing.T) {
	s := runningLive()
	live := &Info{Broadcast: true, Formats: []Format{*s.tracks[audioTrack].f}}
	s.Audio, s.AudioOnly = s.tracks[audioTrack].f, true
	s.source = func(context.Context) (*Info, error) { return live, nil }
	s.noteLiveHead(liveHead(9, 45_000_000), false)
	s.liveHeadAt = time.Now().Add(-time.Hour)
	if !s.renew(context.Background()) {
		t.Fatal("the live did not resume")
	}
	if s.waitsForHeadLocked(s.info, 45_005_000); !s.Live().Active {
		t.Fatal("the live ended while its viewer was paused")
	}
}

func TestASleepingSessionWeighsWhatTheBudgetCounts(t *testing.T) {
	f := newFakeYoutube(t)
	st := sleepStore(f)
	const n = 2000
	all := make([]*Session, n)
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapInuse + m.StackInuse)
	}
	info, err := st.Token().Info(context.Background(), "video")
	if err != nil {
		t.Fatal(err)
	}
	before := heap()
	for i := range all {
		all[i] = st.Create(info, "video", "user", info.SelectVideo(248), info.SelectAudio(251, ""), 60_000, false, 0)
		if i%50 == 49 {
			for _, s := range all[i-49 : i+1] {
				if !plays(s, 60_000) {
					t.Fatal("a session does not play")
				}
				s.sleep()
			}
		}
	}
	time.Sleep(100 * time.Millisecond)
	each := (heap() - before) / n
	t.Logf("a sleeping session weighs %d bytes", each)
	if each > 2*recordBytes {
		t.Fatalf("a sleeping session weighs %d bytes, counted as %d", each, recordBytes)
	}
	for _, s := range all {
		st.Release(s)
	}
}
