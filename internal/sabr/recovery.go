package sabr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// ProbeUser owns the sessions opened to judge an exit; their refusals are verdicts, not signals.
const ProbeUser = "egress-exit-check"

// SetOnHold registers what runs when YouTube puts a playback session on hold or refuses it: SabrSessionStore's
// reportProtectionPending and recoverProtectedPlaybackInfo, which hand the video to TokenSessionAcceptance. atMs is
// where the viewer played when YouTube said no.
func (st *Store) SetOnHold(f func(reason, videoID string, atMs int64)) {
	st.mu.Lock()
	st.onHold = f
	st.mu.Unlock()
}

// SetVideoBlock registers how a refused session tells a video YouTube refuses to everyone from a session it no
// longer serves; such a video is no reason to put the session on hold.
func (st *Store) SetVideoBlock(f func(ctx context.Context, videoID string, err error) bool) {
	st.mu.Lock()
	st.onBlock = f
	st.mu.Unlock()
}

func (st *Store) videoBlocked(ctx context.Context, videoID string, err error) bool {
	st.mu.Lock()
	f := st.onBlock
	st.mu.Unlock()
	return f != nil && f(ctx, videoID, err)
}

// failReload ends a session whose reload the token service could not mint: a video YouTube refuses to everyone
// ends it for good, anything else is the session YouTube no longer serves.
func (s *Session) failReload(ctx context.Context, err error) {
	if s.UserID != ProbeUser && s.store.videoBlocked(ctx, s.VideoID, err) {
		s.fail(FailVideoBlocked, "reload: "+err.Error())
		return
	}
	s.fail(FailSessionChanged, "reload: "+err.Error())
}

func (st *Store) hold(reason, videoID, userID string, atMs int64) {
	if userID == ProbeUser {
		return
	}
	st.mu.Lock()
	f := st.onHold
	st.mu.Unlock()
	if f != nil {
		go f(reason, videoID, atMs)
	}
}

// Protection is the highest stream protection status YouTube gave the session: 1 accepted, 2 on hold (only the
// start of a video plays), 3 attestation required.
func (s *Session) Protection() int32 { return s.protection.Load() }

func (s *Session) noteProtection(status int32) {
	for {
		cur := s.protection.Load()
		if status <= cur || s.protection.CompareAndSwap(cur, status) {
			break
		}
	}
	if status == 2 {
		s.store.hold("sabr_attestation_pending", s.VideoID, s.UserID, s.PlayerMs())
	}
}

// TokenState is the token service's current session: its generation, and whether its identity nears YouTube's
// hourly player limit, so a candidate session should be checked and promoted.
type TokenState struct {
	Generation string `json:"generation"`
	RenewalDue bool   `json:"renewalDue"`
}

// Generation is the token service's current session generation for a video, as TypetypeTokenSabrTokenClient.fetch.
func (t *Token) Generation(ctx context.Context, videoID string, refresh bool) (string, error) {
	st, err := t.State(ctx, videoID, refresh)
	return st.Generation, err
}

func (t *Token) State(ctx context.Context, videoID string, refresh bool) (TokenState, error) {
	var st TokenState
	if t.base == "" {
		return st, ErrNoToken
	}
	u := t.base + "/potoken?videoId=" + url.QueryEscape(videoID)
	if refresh {
		u += "&refresh=true"
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	return st, t.do(req, "/potoken", &st)
}

// Candidate asks the token service for a new session that serves no one until Promote, and returns its generation.
func (t *Token) Candidate(ctx context.Context) (string, error) {
	if t.base == "" {
		return "", ErrNoToken
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", t.base+"/potoken/candidate", nil)
	var st TokenState
	err := t.do(req, "/potoken/candidate", &st)
	return st.Generation, err
}

// Promote makes the candidate session the token service's current one, and drops the playback infos of the
// session it replaces.
func (t *Token) Promote(ctx context.Context, generation string) error {
	if t.base == "" {
		return ErrNoToken
	}
	body, _ := json.Marshal(map[string]string{"generation": generation})
	req, _ := http.NewRequestWithContext(ctx, "POST", t.base+"/potoken/promote", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if err := t.do(req, "/potoken/promote", nil); err != nil {
		return err
	}
	t.Forget()
	return nil
}

func (t *Token) do(req *http.Request, path string, into any) error {
	res, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		io.Copy(io.Discard, res.Body)
		return fmt.Errorf("token %s HTTP %d", path, res.StatusCode)
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into)
}

// Renew is SabrSessionStore.renewTokenSession: ask the token service for a new session and wait, at most 45 s,
// for its generation to change, then drop the playback infos minted with the old one.
func (t *Token) Renew(ctx context.Context, videoID string) {
	prev, _ := t.Generation(ctx, videoID, false)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		if g, err := t.Generation(ctx, videoID, true); err == nil && g != "" && g != prev {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	t.Forget()
}
