package api

import (
	"regexp"

	"typetype.dev/server/internal/youtube"
)

var (
	musicChannelName = regexp.MustCompile(`( - Topic|VEVO)$`)

	// How music is titled: a release, a performance, a compilation, or the word itself in a few languages.
	musicTitle = regexp.MustCompile(`(?i)official\s+(music\s+|lyric\s+|hd\s+|4k\s+)?(video|audio|visuali[sz]er|mv)|\(\s*(official\s+)?audio\s*\)` +
		`|\blyrics?\b|\bm/?v\b|\s[-–—]\s.*\b(feat|ft)\.|\b(feat|ft)\..*\s[-–—]\s|\(prod\.|\bprod\.\s+by|clip\s+officiel|vid[eé]o\s+oficial|videoclip|\bofficial\s+clip` +
		`|\bfull\s+album\b|\b(ost|soundtrack)\b|\bremix\b|\bkaraoke\b|\(live\b|\blive\s+(at|from|in|on)\b|\bacoustic\b|\bcover\b` +
		`|\bofficial\s+live|歌ってみた|【mv】|\bslowed\b|\breverb\b|nightcore|bass\s+boosted|8d\s+audio|\bplaylist\b|\bmix\b|\bmixtape\b` +
		`|\bdj\s+set\b|\b(music|musique|m[uú]sicas?|musik|m[uü]zik|musica)\b|\b(songs?|chansons?|canciones|lagu|hits)\b` +
		`|\b(concerto|symphony|symphonie|sonata|sonate|orchestra)\b|nursery\s+rhymes|comptines|\blo-?fi\b|\bbeats\b|\binstrumental\b` +
		`|\bpiano\b|\bgreatest\s+hits\b|\bradio\b|24/7`)

	// What talks about music without being music: a reaction, a lesson, a story, a game.
	aboutMusicTitle = regexp.MustCompile(`(?i)\b(reacts?|reaction|reacting|r[eé]agit|tutorial|tuto|lesson|how to|class|review|explained|analysis` +
		`|analyse|podcast|interview|documentary|documentaire|vlog|breakdown|tier list|behind the scenes|making of|unboxing|asmr|tabs?|chords` +
		`|guess|quiz|story of|history of|histoire|theory|th[eé]orie|gear|collection|rundown|news|workout|practice|learn|beginners?|ranked` +
		`|ranking|worst|why|how|vs|choreography|chor[eé]graphie|behind the|breaks? down|trailer|gameplay|copying|stand.?up|comedy` +
		`|recipe|recette|bake|bread|dough)\b`)
)

// titledAsMusic reads the video itself in a list: a title written the way music is, or a channel YouTube made for an
// artist.
func titledAsMusic(v youtube.VideoItem) bool {
	if musicChannelName.MatchString(v.UploaderName) {
		return true
	}
	return musicTitle.MatchString(v.Title) && !aboutMusicTitle.MatchString(v.Title)
}
