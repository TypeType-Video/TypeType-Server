// Package captions reads the automatic captions YouTube writes, which time every word.
package captions

import (
	"bytes"
	"html"
	"strconv"
	"strings"
)

// Track is the captions of a video, and the language they are in.
type Track struct {
	Language string
	Words    []Word
}

// Word is one word of the captions, on the video's clock.
type Word struct {
	StartMs int64
	EndMs   int64
	Text    string
}

// Read reads an automatic WebVTT track. Each cue repeats the line before it, then adds one: that last line is the
// only one read. A track a person wrote times whole sentences, so it has no words here.
func Read(vtt []byte) Track {
	if !bytes.Contains(vtt, []byte("<c>")) {
		return Track{}
	}
	var t Track
	var from, to int64
	last := ""
	for line := range strings.SplitSeq(string(vtt), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if start, rest, ok := strings.Cut(line, " --> "); ok {
			end, _, _ := strings.Cut(rest, " ")
			from, to, last = clock(start), clock(end), ""
			continue
		}
		if tag, ok := strings.CutPrefix(line, "Language: "); ok && len(t.Words) == 0 {
			t.Language = tag
			continue
		}
		if line != "" {
			last = line
			continue
		}
		t.Words = spoken(t.Words, last, from, to)
		from, to = 0, 0
	}
	t.Words = spoken(t.Words, last, from, to)
	return t
}

func spoken(out []Word, line string, at, end int64) []Word {
	if end <= at {
		return out
	}
	for line != "" {
		text, next, rest := cut(line, end)
		if text = clean(text); text != "" && next >= at {
			out = append(out, Word{StartMs: at, EndMs: next, Text: text})
		}
		at, line = next, rest
	}
	return out
}

// cut splits a line at its first time: what comes before it, the time, and what comes after. end is the time of the
// last word.
func cut(s string, end int64) (text string, next int64, rest string) {
	for i := range len(s) {
		if s[i] != '<' {
			continue
		}
		tag, after, ok := strings.Cut(s[i+1:], ">")
		if t := clock(tag); ok && t >= 0 {
			return s[:i], t, after
		}
	}
	return s, end, ""
}

var tags = strings.NewReplacer("<c>", "", "</c>", "")

func clean(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(html.UnescapeString(tags.Replace(s)), "\u00a0", " "))
}

// clock reads 01:02:03.456, or returns -1.
func clock(s string) int64 {
	p := strings.Split(s, ":")
	if len(p) != 3 {
		return -1
	}
	h, err1 := strconv.ParseInt(p[0], 10, 32)
	m, err2 := strconv.ParseInt(p[1], 10, 32)
	sec, err3 := strconv.ParseFloat(p[2], 64)
	if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || sec < 0 {
		return -1
	}
	return h*3_600_000 + m*60_000 + int64(sec*1000+0.5)
}
