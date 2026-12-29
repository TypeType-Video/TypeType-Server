package api

import (
	"strings"
	"unicode"

	"typetype.dev/server/internal/youtube"
)

// How music is titled: a release, a performance, a compilation, or the word itself in a few languages. Titles are read
// word by word: one expression holding all of this took a tenth of a millisecond per title, on lists of hundreds.
var (
	musicWords = wordSet(`lyrics lyric mv remix karaoke acoustic cover ost soundtrack videoclip slowed reverb nightcore playlist mix mixtape
		music musique música músicas musica musicas musik müzik muzik song songs chanson chansons canciones lagu hits concerto symphony symphonie
		sonata sonate orchestra comptines lofi beats instrumental piano radio concert concerts letra letras medley`)
	musicPairs = pairSet(`clip officiel, video oficial, vídeo oficial, full album, bass boosted, 8d audio, dj set, nursery rhymes, lo fi, 24 7,
		extended version, prod by, m v, official video, official audio, official visualizer, official visualiser, official mv, official clip,
		official live, live at, live from, live in, live on, live session, live sessions, jam session, jam sessions, studio session,
		studio sessions, vinyl session, vinyl sessions, live performance, video clip, album completo, álbum completo`)
	// "Official Music Video": what may stand after "official", and what then ends it.
	officialThen = wordSet(`music lyric hd 4k`)
	officialEnd  = wordSet(`video audio visualizer visualiser mv`)
	musicMarks   = []string{"(live", "(audio)", "(prod.", "歌ってみた", "【mv】"}
	titleDashes  = []string{" - ", " – ", " — "}

	// What talks about music without being music: a reaction, a lesson, a story, a game.
	aboutMusicWords = wordSet(`reacts react reaction reacting réagit reagit tutorial tuto lesson class review explained analysis analyse podcast
		interview documentary documentaire vlog breakdown unboxing asmr tab tabs chords guess quiz histoire theory théorie theorie gear collection
		rundown news workout practice learn beginner beginners ranked ranking worst why how vs choreography chorégraphie choregraphie trailer
		gameplay copying standup comedy recipe recette bake bread dough`)
	aboutMusicPairs = pairSet(`tier list, behind the, making of, story of, history of, break down, breaks down, stand up`)
)

func wordSet(list string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(list) {
		set[word] = true
	}
	return set
}

func pairSet(list string) map[[2]string]bool {
	set := map[[2]string]bool{}
	for _, pair := range strings.Split(list, ",") {
		if words := strings.Fields(pair); len(words) == 2 {
			set[[2]string{words[0], words[1]}] = true
		}
	}
	return set
}

// titleWords cuts a lowercase title into its words and tells which ones a dot follows.
func titleWords(lower string) (words []string, dotted []bool) {
	start := -1
	for i, r := range lower {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			words, dotted, start = append(words, lower[start:i]), append(dotted, r == '.'), -1
		}
	}
	if start >= 0 {
		words, dotted = append(words, lower[start:]), append(dotted, false)
	}
	return words, dotted
}

// namedAfterChannel is "Artist - Song" on the artist's own channel.
func namedAfterChannel(lower, channel string) bool {
	name := strings.ToLower(strings.TrimSpace(channel))
	rest, found := strings.CutPrefix(strings.TrimPrefix(lower, "@"), name)
	if !found || len(name) < 2 {
		return false
	}
	for _, dash := range titleDashes {
		if strings.HasPrefix(rest, dash) {
			return true
		}
	}
	return false
}

// titledAsMusic reads the video itself in a list: a title written the way music is, or a channel YouTube made for an
// artist.
func titledAsMusic(v youtube.VideoItem) bool {
	if strings.HasSuffix(v.UploaderName, " - Topic") || strings.HasSuffix(v.UploaderName, "VEVO") {
		return true
	}
	lower := strings.ToLower(v.Title)
	words, dotted := titleWords(lower)
	music := namedAfterChannel(lower, v.UploaderName)
	for _, mark := range musicMarks {
		music = music || strings.Contains(lower, mark)
	}
	dashed := false
	for _, dash := range titleDashes {
		dashed = dashed || strings.Contains(lower, dash)
	}
	for i, word := range words {
		next, after := "", ""
		if i+1 < len(words) {
			next = words[i+1]
		}
		if i+2 < len(words) {
			after = words[i+2]
		}
		pair := [2]string{word, next}
		if aboutMusicWords[word] || aboutMusicPairs[pair] {
			return false
		}
		// "Artist - Song (feat. Someone)": without the dash, "feat." is as often a guest in a video about anything.
		featured := dashed && dotted[i] && (word == "feat" || word == "ft")
		music = music || musicWords[word] || musicPairs[pair] || featured || word == "official" && officialThen[next] && officialEnd[after]
	}
	return music
}
