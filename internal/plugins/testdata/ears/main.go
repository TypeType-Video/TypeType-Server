// Command ears is a plugin that hears what its user plays. The user's "mode" setting picks what it does with it.
package main

import (
	"encoding/json"

	"github.com/extism/go-pdk"
)

//go:wasmimport extism:host/user tt_http_fetch
func ttFetch(uint64) uint64

//go:wasmimport extism:host/user tt_captions
func ttCaptions(uint64) uint64

func host(fn func(uint64) uint64, v any) []byte {
	b, _ := json.Marshal(v)
	in := pdk.AllocateBytes(b)
	out := pdk.FindMemory(fn(in.Offset()))
	return out.ReadBytes()
}

func ok(v any) int32 {
	pdk.OutputJSON(map[string]any{"ok": v})
	return 0
}

type moment struct {
	StartMs int64 `json:"startMs"`
	EndMs   int64 `json:"endMs"`
}

//go:wasmexport info
func info() int32 {
	return ok(map[string]any{
		"id": "dev.typetype.ears", "version": "1.0.0", "api": 1, "name": "Ears", "license": "GPL-3.0-only",
		"capabilities": []string{"audio"},
		"network":      map[string]any{"local": []string{"setting:service"}},
		"settings":     []map[string]any{{"key": "service", "label": "Service", "type": "list"}},
		"account":      map[string]any{"settings": []map[string]any{{"key": "mode", "label": "Mode", "type": "string"}}},
	})
}

// audio silences the third to fifth second of each piece, unless the mode says otherwise.
//
//go:wasmexport audio
func audio() int32 {
	var req struct {
		Account struct {
			Settings map[string]string `json:"settings"`
		} `json:"account"`
		Clip struct {
			StartMs int64 `json:"startMs"`
			EndMs   int64 `json:"endMs"`
		} `json:"clip"`
	}
	pdk.InputJSON(&req)
	mute := []moment{{req.Clip.StartMs + 3000, req.Clip.StartMs + 5000}}
	switch req.Account.Settings["mode"] {
	case "outside":
		mute = append(mute, moment{req.Clip.EndMs + 60_000, req.Clip.EndMs + 61_000})
	case "backwards":
		mute = []moment{{req.Clip.EndMs, req.Clip.StartMs}}
	case "trap":
		panic("no")
	case "captions":
		var page struct {
			Ready bool     `json:"ready"`
			Words []moment `json:"words"`
		}
		json.Unmarshal(host(ttCaptions, map[string]any{"waitMs": 60_000}), &page)
		if mute = page.Words; !page.Ready {
			pdk.OutputJSON(map[string]any{"error": map[string]string{"code": "unavailable"}})
			return 0
		}
	case "ask":
		var addresses []string
		raw, _ := pdk.GetConfig("service")
		json.Unmarshal([]byte(raw), &addresses)
		var res struct {
			Body  string          `json:"body"`
			Error json.RawMessage `json:"error"`
		}
		json.Unmarshal(host(ttFetch, map[string]any{"method": "POST", "url": "http://" + addresses[0] + "/", "form": []map[string]any{
			{"name": "model", "value": "small"}, {"name": "file", "fileName": "piece.aac", "sound": true}}}), &res)
		if res.Error != nil || json.Unmarshal([]byte(res.Body), &mute) != nil {
			pdk.OutputJSON(map[string]any{"error": map[string]string{"code": "unavailable", "detail": string(res.Error)}})
			return 0
		}
	}
	return ok(map[string]any{"mute": mute})
}

func main() {}
