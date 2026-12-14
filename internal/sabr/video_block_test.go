package sabr

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBlockedVideoEndsItsSessionWithoutPuttingItOnHold(t *testing.T) {
	for _, blocked := range []bool{true, false} {
		st := NewStore(Options{})
		held := make(chan string, 1)
		st.SetOnHold(func(reason, _ string, _ int64) { held <- reason })
		st.SetVideoBlock(func(context.Context, string, error) bool { return blocked })
		s := heldSession(st, "s", 0, 0)

		s.failReload(context.Background(), errors.New("refused"))

		kind, _ := s.Failure()
		select {
		case reason := <-held:
			if blocked {
				t.Fatalf("a blocked video put the session on hold (%s)", reason)
			}
		case <-time.After(200 * time.Millisecond):
			if !blocked {
				t.Fatal("a refused session was not put on hold")
			}
		}
		if want := map[bool]string{true: FailVideoBlocked, false: FailSessionChanged}[blocked]; kind != want {
			t.Fatalf("blocked=%v: kind %q, want %q", blocked, kind, want)
		}
	}
}
