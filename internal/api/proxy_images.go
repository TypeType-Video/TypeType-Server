package api

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	maxKeptImage    = 512 << 10
	shortLivedSecs  = 100
	keptCacheHeader = "public, max-age=86400"
	// Most thumbnails are asked for once: a new one stays a short while, and the day only once it is asked for again,
	// so images do not push the other answers out of the shared cache.
	imageTrial = 2 * time.Hour
	imageTTL   = 24 * time.Hour
)

var imageFlights singleflight.Group

type keptImage struct {
	contentType string
	body        string
	keptAt      time.Time
}

func imageKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return "go:image:" + hex.EncodeToString(sum[:16])
}

// readImage gathers the time, the content type and the raw bytes in the form they are kept in: base64 would take a
// third more memory.
func readImage(res *http.Response, now time.Time) (string, error) {
	ct := res.Header.Get("Content-Type")
	var b strings.Builder
	b.Grow(9 + len(ct) + int(res.ContentLength))
	b.Write(binary.BigEndian.AppendUint64(nil, uint64(now.Unix())))
	b.WriteByte(byte(len(ct)))
	b.WriteString(ct)
	_, err := io.Copy(&b, res.Body)
	return b.String(), err
}

func decodeKeptImage(v string) (keptImage, bool) {
	if len(v) < 9 || len(v) < 9+int(v[8]) {
		return keptImage{}, false
	}
	at := int64(binary.BigEndian.Uint64([]byte(v[:8])))
	end := 9 + int(v[8])
	return keptImage{contentType: v[9:end], body: v[end:], keptAt: time.Unix(at, 0)}, true
}

func (s *Server) keptImage(ctx context.Context, key string) (keptImage, bool) {
	v, ok, _ := s.Cache.Get(ctx, key)
	if !ok {
		return keptImage{}, false
	}
	img, ok := decodeKeptImage(v)
	if ok && time.Since(img.keptAt) < imageTrial {
		go s.Cache.ExpireAt(context.Background(), key, img.keptAt.Add(imageTTL))
	}
	return img, ok
}

// imageOrResponse asks the source once for everyone waiting on the same image. An answer that is not worth keeping
// comes back as the open response, to the caller that asked for it; the others then ask for themselves.
func (s *Server) imageOrResponse(key string, ask func() (*http.Response, error)) (img keptImage, kept bool, res *http.Response, err error) {
	v, _, _ := imageFlights.Do(key, func() (any, error) {
		if res, err = ask(); err != nil || !keepable(res) {
			return nil, nil
		}
		defer res.Body.Close()
		var v string
		if v, err = readImage(res, time.Now()); err != nil {
			return nil, nil
		}
		go s.Cache.Set(context.Background(), key, v, imageTrial)
		found, _ := decodeKeptImage(v)
		return found, nil
	})
	if found, ok := v.(keptImage); ok {
		return found, true, nil, nil
	}
	if res == nil && err == nil {
		res, err = ask()
	}
	return keptImage{}, false, res, err
}

func keepable(res *http.Response) bool {
	ct := res.Header.Get("Content-Type")
	return res.StatusCode == http.StatusOK && strings.HasPrefix(ct, "image/") && len(ct) < 256 &&
		maxAge(res.Header.Get("Cache-Control")) >= shortLivedSecs && res.ContentLength >= 0 && res.ContentLength <= maxKeptImage
}

func (i keptImage) write(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", i.contentType)
	h.Set("Content-Length", strconv.Itoa(len(i.body)))
	h.Set("Cache-Control", keptCacheHeader)
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, i.body)
}
