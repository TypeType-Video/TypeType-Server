package api

import "testing"

func TestLanguageTag(t *testing.T) {
	for _, tag := range []string{"fr", "en-US", "zh-Hans-CN", "pt-BR", "fil"} {
		if !languageTag.MatchString(tag) {
			t.Errorf("%q refused", tag)
		}
	}
	for _, tag := range []string{"", "f", "french", "fr_FR", "fr-", "fr\n", "fr;x"} {
		if languageTag.MatchString(tag) {
			t.Errorf("%q accepted", tag)
		}
	}
}
