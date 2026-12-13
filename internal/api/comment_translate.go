package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"typetype.dev/server/internal/httpx"
)

const (
	translateMaxRunes = 20000
	translateTimeout  = 10 * time.Second
)

var (
	languageTag = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)
	// translations caps how many comments are translated at once on the instance's address.
	translations = make(chan struct{}, 8)
)

type translateRequest struct {
	Text     string `json:"text"`
	Language string `json:"language"`
}

type translateResponse struct {
	Text string `json:"text"`
}

func (s *Server) commentTranslate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.publicAccess(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var req translateRequest
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Text) == "" || utf8.RuneCountInString(req.Text) > translateMaxRunes {
		plain(w, r, http.StatusBadRequest, "Invalid 'text'")
		return
	}
	if !languageTag.MatchString(req.Language) {
		plain(w, r, http.StatusBadRequest, "Invalid 'language'")
		return
	}
	area := cacheArea[translateResponse]{name: "comment-translation", admit: func(translateResponse) admission { return valid(3600) }}
	key := publicCacheKey("comment-translation", strings.ToLower(req.Language), req.Text)
	res, f := publicCached(s, r.Context(), area, key, func(ctx context.Context) (translateResponse, *extractFail) {
		return s.translateComment(ctx, req)
	})
	if f != nil {
		httpx.Error(w, r, f.Status, f.Message, f.Code)
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

func (s *Server) translateComment(ctx context.Context, req translateRequest) (translateResponse, *extractFail) {
	ctx, cancel := context.WithTimeout(ctx, translateTimeout)
	defer cancel()
	select {
	case translations <- struct{}{}:
		defer func() { <-translations }()
	case <-ctx.Done():
		return translateResponse{}, &extractFail{Status: http.StatusServiceUnavailable, Message: "Too many translations", Code: "error", bad: true}
	}
	text, err := s.YT.Translate(ctx, req.Text, req.Language)
	if err != nil {
		s.Log.Warn("comment translation", "language", req.Language, "err", err)
		return translateResponse{}, &extractFail{Status: http.StatusUnprocessableEntity, Message: "Could not translate this comment", Code: "error"}
	}
	return translateResponse{Text: text}, nil
}
