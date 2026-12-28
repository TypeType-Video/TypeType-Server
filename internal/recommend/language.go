package recommend

import (
	"strings"
	"unicode"
)

// everyday are words of one language that the others here do not write. The same list reads titles in Signals.
var everyday = map[string]string{
	"en": "to of in is a it on at be the and this that with you your what when how they are was were from his her my who why she " +
		"just will can have has their its an for not don't it's i'm",
	"fr": "les des une est dans avec pour vous nous cette ces sur pas qui mais je il elle ça au aux du j'ai c'est mon ton son leur " +
		"quand comment pourquoi être fait tu et",
	"es": "el los las una del con para por pero cómo como este esta esto más muy cuando porque qué hay está tiene hacer hace mejor " +
		"sin eso le lo al y",
	"pt": "não uma você isso foi com para mais muito quando porque é são está meu minha ele ela como fazer melhor sem dos das na no " +
		"ao seu sua essa esse um",
	"it": "il gli della che non con per sono questo questa più come perché quando è una nel alla di mio cosa ho dei delle lo",
	"de": "der die das und ist nicht mit ein eine ich du wie wenn auf für von dem den im sich so auch was wir zum zur aus bei",
	"nl": "het een van niet met voor deze dit zijn wat als maar ik je naar ook bij wordt",
	"pl": "nie jest się to na jak co czy dla tego tak ale już przez",
	"tr": "bir bu ve için çok ne var gibi daha nasıl değil mi ile kadar",
	"id": "yang dan ini itu untuk dengan tidak ada dari bisa kalau saat orang jadi cara di",
	"vi": "của và là không có này cho một người được với khi những",
	"ro": "și este nu cu pentru care din mai sunt cum când",
}

// ownLetters are letters and marks only one of these languages writes.
var ownLetters = map[string]string{"es": "ñ¿¡", "pt": "ãõ", "de": "ß", "pl": "ąęłńśźż", "tr": "ığş", "vi": "ơưđạ", "ro": "ăț"}

const (
	// A title needs two everyday words no other language here shares, or one and a letter of its own.
	sureLanguage  = 1.6
	aheadLanguage = 1.5
	lettersSay    = 0.8
)

var languagesOfWord, languageOfLetter = indexLanguages()

func indexLanguages() (map[string][]string, map[rune]string) {
	byWord, byLetter := map[string][]string{}, map[rune]string{}
	for language, list := range everyday {
		for _, w := range strings.Fields(list) {
			byWord[w] = append(byWord[w], language)
		}
	}
	for language, letters := range ownLetters {
		for _, r := range letters {
			byLetter[r] = language
		}
	}
	return byWord, byLetter
}

// untagged is a title without its hashtags and the names it calls.
func untagged(title string) string {
	kept := strings.Fields(title)
	out := kept[:0]
	for _, f := range kept {
		if i := strings.IndexAny(f, "#@"); i >= 0 {
			f = f[:i]
		}
		if f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}

// Nameless is a title made of hashtags alone, or none.
func Nameless(title string) bool { return !strings.ContainsFunc(untagged(title), unicode.IsLetter) }

// languageOf is the language of a title in Latin letters, or nothing when its words do not say.
func languageOf(title string) string {
	text := strings.ReplaceAll(strings.ToLower(untagged(title)), "’", "'")
	found := map[string]float64{}
	for _, r := range text {
		if language, ok := languageOfLetter[r]; ok {
			found[language] = lettersSay
		}
	}
	once := map[string]bool{}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' }) {
		if w = strings.Trim(w, "'"); once[w] {
			continue
		}
		once[w] = true
		for _, language := range languagesOfWord[w] {
			found[language] += 1 / float64(len(languagesOfWord[w]))
		}
	}
	first, best, second := "", 0.0, 0.0
	for language, v := range found {
		if v > best || v == best && language < first {
			first, best, second = language, v, best
		} else {
			second = max(second, v)
		}
	}
	if best < sureLanguage || best < aheadLanguage*second {
		return ""
	}
	return first
}
