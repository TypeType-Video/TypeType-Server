package youtube

import (
	"regexp"
	"strconv"
	"strings"
)

const (
	minChapters       = 3
	minChapterSeconds = 10
	chapterSeparators = " \t-–—:|.•·►▶()[]"
)

var (
	chapterStartRe = regexp.MustCompile(`^[^\p{L}\p{N}]*((?:\d{1,2}:)?\d{1,2}:\d{2})(?:[^\d:]|$)(.*)$`)
	chapterEndRe   = regexp.MustCompile(`^(.*[^\d:])((?:\d{1,2}:)?\d{1,2}:\d{2})[^\p{L}\p{N}]*$`)
)

func nextChapters(w *Watch, n map[string]any) []Chapter {
	var out []Chapter
	for _, p := range List(n, "engagementPanels") {
		panel := Obj(p, "engagementPanelSectionListRenderer")
		if Str(panel, "panelIdentifier") != "engagement-panel-macro-markers-description-chapters" {
			continue
		}
		for _, c := range List(panel, "content", "macroMarkersListRenderer", "contents") {
			m := Obj(c, "macroMarkersListItemRenderer")
			start, ok := Num(m, "onTap", "watchEndpoint", "startTimeSeconds")
			title := Text(m["title"])
			if !ok || title == "" || int64(start) > w.Duration {
				continue
			}
			u := WatchURL(w.ID) + "?t=" + strconv.Itoa(int(start))
			ch := Chapter{Title: title, StartTimeSeconds: int(start), URL: &u}
			if prev := LastURL(List(m, "thumbnail", "thumbnails")); prev != "" {
				ch.PreviewURL = &prev
			}
			out = append(out, ch)
		}
	}
	return out
}

// descriptionChapters reads the chapters a description lists, by the rules YouTube publishes: the first at 0:00, at
// least three, in order, ten seconds each. They stand in for those of /next, which YouTube at times refuses or leaves out.
func descriptionChapters(id, description string, duration int64) []Chapter {
	var out []Chapter
	for line := range strings.Lines(description) {
		line = strings.TrimSpace(line)
		stamp, title := "", ""
		if m := chapterStartRe.FindStringSubmatch(line); m != nil {
			stamp, title = m[1], m[2]
		} else if m := chapterEndRe.FindStringSubmatch(line); m != nil {
			stamp, title = m[2], m[1]
		}
		title = strings.Trim(title, chapterSeparators)
		if stamp == "" || title == "" {
			continue
		}
		start := stampSeconds(stamp)
		if len(out) == 0 && start != 0 {
			continue
		}
		if len(out) > 0 && start < out[len(out)-1].StartTimeSeconds+minChapterSeconds {
			return nil
		}
		u := WatchURL(id) + "?t=" + strconv.Itoa(start)
		out = append(out, Chapter{Title: title, StartTimeSeconds: start, URL: &u})
	}
	if len(out) < minChapters || int64(out[len(out)-1].StartTimeSeconds+minChapterSeconds) > duration {
		return nil
	}
	return out
}

func stampSeconds(stamp string) int {
	seconds := 0
	for part := range strings.SplitSeq(stamp, ":") {
		n, _ := strconv.Atoi(part)
		seconds = seconds*60 + n
	}
	return seconds
}
