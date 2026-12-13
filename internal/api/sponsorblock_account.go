package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/httpx"
)

// SponsorBlock asks for at least 30 characters, and official clients export their id as plain letters and digits.
var sponsorUserRe = regexp.MustCompile(`^[A-Za-z0-9_-]{30,128}$`)

const (
	sponsorRenewEvery = 5 * time.Second
	sponsorRenewedMax = 256
)

// sponsorRenewals keeps the segments read again after someone submitted one, until the copy kept with the video page
// expires.
type sponsorRenewals struct {
	mu    sync.Mutex
	items map[string]sponsorRenewal
}

type sponsorRenewal struct {
	segments []sponsorSegment
	at       time.Time
}

func (c *sponsorRenewals) get(id string) ([]sponsorSegment, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.items[id]
	if !ok || time.Since(r.at) > sponsorTTL {
		return nil, time.Time{}, false
	}
	return r.segments, r.at, true
}

func (c *sponsorRenewals) put(id string, segs []sponsorSegment) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[string]sponsorRenewal{}
	}
	if len(c.items) >= sponsorRenewedMax {
		oldest, at := "", time.Now()
		for k, r := range c.items {
			if r.at.Before(at) {
				oldest, at = k, r.at
			}
		}
		delete(c.items, oldest)
	}
	c.items[id] = sponsorRenewal{segs, time.Now()}
}

// renew asks SponsorBlock again, at most once every few seconds per video.
func (sb *sponsorBlock) renew(ctx context.Context, id string) ([]sponsorSegment, error) {
	if segs, at, ok := sb.renewed.get(id); ok && time.Since(at) < sponsorRenewEvery {
		return segs, nil
	}
	segs, err := sb.fetch(ctx, id)
	if err != nil {
		return nil, err
	}
	sb.renewed.put(id, segs)
	sb.remember(ctx, id, segs)
	return segs, nil
}

func (s *Server) sponsorBlockRoutes(rt *Router) {
	rt.Handle("GET", "/sponsorblock/segments", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		id := r.URL.Query().Get("videoId")
		if !videoIDRe.MatchString(id) {
			plain(w, r, http.StatusBadRequest, "Invalid video id")
			return
		}
		if r.URL.Query().Get("fresh") == "true" && !isGuest(user) {
			segs, err := s.sponsor.renew(r.Context(), id)
			if err != nil {
				httpx.Error(w, r, http.StatusBadGateway, "SponsorBlock did not answer", "sponsorblock_unavailable")
				return
			}
			httpx.JSON(w, http.StatusOK, map[string]any{"segments": segs, "available": true})
			return
		}
		res := s.sponsor.segments(r.Context(), id)
		httpx.JSON(w, http.StatusOK, map[string]any{"segments": res.segments, "available": res.available})
	}))
	rt.Handle("GET", "/sponsorblock/identity", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		if guestRefused(w, r, user, "Guest users have no SponsorBlock identity") {
			return
		}
		id, err := s.sponsorIdentity(r.Context(), s.identityUser(r.Context(), user))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.JSON(w, http.StatusOK, map[string]any{"userId": id})
	}))
	rt.Handle("PUT", "/sponsorblock/identity", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		if guestRefused(w, r, user, "Guest users have no SponsorBlock identity") {
			return
		}
		var req struct {
			UserID string `json:"userId"`
		}
		if !decodeOr(w, r, &req, "Invalid request body") {
			return
		}
		req.UserID = strings.TrimSpace(req.UserID)
		if !sponsorUserRe.MatchString(req.UserID) {
			plain(w, r, http.StatusBadRequest, "Invalid SponsorBlock user id")
			return
		}
		if _, err := s.DB.Exec(r.Context(), `INSERT INTO sponsorblock_identities (user_id, private_id, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET private_id = EXCLUDED.private_id, updated_at = EXCLUDED.updated_at`,
			s.identityUser(r.Context(), user), req.UserID, time.Now().UnixMilli()); err != nil {
			s.fail(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.JSON(w, http.StatusOK, map[string]any{"userId": req.UserID})
	}))
}

// sponsorIdentity is the one private id an account signs its segments and votes with, on every device and profile.
// SponsorBlock moderates by this id, so it is made once and never renewed.
func (s *Server) sponsorIdentity(ctx context.Context, owner string) (string, error) {
	raw := make([]byte, 24)
	rand.Read(raw)
	if _, err := s.DB.Exec(ctx, `INSERT INTO sponsorblock_identities (user_id, private_id, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO NOTHING`, owner, hex.EncodeToString(raw), time.Now().UnixMilli()); err != nil {
		return "", err
	}
	var id string
	err := s.DB.QueryRow(ctx, "SELECT private_id FROM sponsorblock_identities WHERE user_id = $1", owner).Scan(&id)
	return id, err
}
