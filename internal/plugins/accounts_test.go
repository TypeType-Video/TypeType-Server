package plugins

import (
	"strings"
	"testing"
)

func TestAccountChangesAreChecked(t *testing.T) {
	fields := []Setting{{Key: "token", Type: SettingSecret}, {Key: "name", Type: SettingString}, {Key: "show", Type: SettingBool}}
	settings := map[string]any{}
	if err := applySettings(fields, settings, map[string]any{"name": " me ", "show": true}); err != nil || settings["name"] != "me" {
		t.Fatalf("%v %v", settings, err)
	}
	bad := []map[string]any{{"token": "x"}, {"missing": "x"}, {"show": "yes"}, {"name": true}, {"name": strings.Repeat("a", 501)}}
	for _, c := range bad {
		if err := applySettings(fields, settings, c); err == nil {
			t.Fatalf("accepted %v", c)
		}
	}
	secrets := map[string]string{}
	value, empty, long := " abc ", " ", strings.Repeat("a", 4097)
	if err := applySecrets(fields, secrets, map[string]*string{"token": &value}); err != nil || secrets["token"] != "abc" {
		t.Fatalf("%v %v", secrets, err)
	}
	for _, c := range []map[string]*string{{"name": &value}, {"token": &empty}, {"token": &long}} {
		if err := applySecrets(fields, secrets, c); err == nil {
			t.Fatalf("accepted %v", c)
		}
	}
	if err := applySecrets(fields, secrets, map[string]*string{"token": nil}); err != nil || len(secrets) != 0 {
		t.Fatalf("clearing: %v %v", secrets, err)
	}
}
