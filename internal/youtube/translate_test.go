package youtube

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type fakeTranslator struct {
	answer string
	action string
}

func (f *fakeTranslator) RoundTrip(r *http.Request) (*http.Response, error) {
	body := ""
	if strings.HasSuffix(r.URL.Path, "/perform_comment_action") {
		var sent struct{ Actions []string }
		json.NewDecoder(r.Body).Decode(&sent)
		f.action = sent.Actions[0]
		body = `{"frameworkUpdates":{"entityBatchUpdate":{"mutations":[{"payload":{"commentEntityPayload":{"translatedContent":{"content":` + f.answer + `}}}}]}}}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

func TestTranslateSendsPlainTextAndAnswersCommentHTML(t *testing.T) {
	f := &fakeTranslator{answer: `"Tom & moi 😂\n\nMerci <3"`}
	c := NewClientWithHTTP(&http.Client{Transport: f})

	got, err := c.Translate(context.Background(), "Tom &amp; me 😂<br>Thanks &lt;3", "fr")

	if err != nil || got != "Tom &amp; moi 😂<br>Merci &lt;3" {
		t.Fatalf("got %q, err %v", got, err)
	}
	plain, _ := url.QueryUnescape(f.action)
	if strings.ContainsAny(plain, "+/") {
		t.Fatalf("action %q is not in the URL alphabet", plain)
	}
	raw, err := base64.URLEncoding.DecodeString(plain)
	if err != nil || !bytes.Contains(raw, []byte("Tom & me 😂\nThanks <3")) || !bytes.HasSuffix(raw, []byte("\x22\x02fr")) {
		t.Fatalf("raw %q, err %v", raw, err)
	}
}

func TestTranslateKeepsTheParagraphsOfTheComment(t *testing.T) {
	f := &fakeTranslator{answer: `"Un\n\nDeux\nTrois"`}
	c := NewClientWithHTTP(&http.Client{Transport: f})

	got, err := c.Translate(context.Background(), "One<br><br>Two<br>Three", "fr")

	if err != nil || got != "Un<br><br>Deux<br>Trois" {
		t.Fatalf("got %q, err %v", got, err)
	}
}

func TestTranslateFailsWhenYouTubeHasNoTranslation(t *testing.T) {
	c := NewClientWithHTTP(&http.Client{Transport: &fakeTranslator{answer: `""`}})

	if _, err := c.Translate(context.Background(), "One", "xx"); !errors.Is(err, ErrNoTranslation) {
		t.Fatalf("err %v", err)
	}
}
