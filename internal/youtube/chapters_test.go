package youtube

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestChaptersAreReadFromTheDescription(t *testing.T) {
	for name, c := range map[string]struct{ description, want string }{
		"at the start":                 {"Recorded at 20:15.\n\n0:00 Intro\n01:05 - The second: part 2\n(1:02:03) End\n\nMore", "0 Intro|65 The second: part 2|3723 End|"},
		"at the end":                   {"Intro 0:00\nMiddle — 2:00\nEnd (3:00)", "0 Intro|120 Middle|180 End|"},
		"not from the beginning":       {"0:30 One\n1:00 Two\n2:00 Three", ""},
		"only two":                     {"0:00 One\n1:00 Two", ""},
		"out of order":                 {"0:00 One\n2:00 Two\n1:00 Three", ""},
		"too short":                    {"0:00 One\n0:05 Two\n1:00 Three", ""},
		"after the end":                {"0:00 One\n1:00 Two\n3:00:00 Three", ""},
		"a description without a list": {"Live at 10:00, see you there", ""},
	} {
		got := ""
		for _, ch := range descriptionChapters("id", c.description, 4000) {
			got += fmt.Sprintf("%d %s|", ch.StartTimeSeconds, ch.Title)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

type withoutNext struct{}

func (withoutNext) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := 403, `{}`
	if strings.HasSuffix(r.URL.Path, "/player") {
		status, body = 200, `{"videoDetails":{"title":"T","lengthSeconds":"600","shortDescription":"0:00 One\n1:00 Two\n2:00 Three"}}`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

func TestARefusedNextLeavesTheChaptersOfTheDescription(t *testing.T) {
	w, err := NewClientWithHTTP(&http.Client{Transport: withoutNext{}}).FetchWatch(t.Context(), "vid")
	if err != nil || len(w.Chapters) != 3 || w.Chapters[2].StartTimeSeconds != 120 {
		t.Fatalf("chapters %+v %v", w, err)
	}
}
