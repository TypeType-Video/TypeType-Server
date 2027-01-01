// Command account is the account plugin the runtime tests load. It tries every way a plugin could let a user's
// secret out, picked by the title of the playback event.
package main

import (
	"encoding/json"

	"github.com/extism/go-pdk"
)

//go:wasmimport extism:host/user tt_kv_set
func ttKVSet(uint64) uint64

//go:wasmimport extism:host/user tt_timer_set
func ttTimerSet(uint64) uint64

//go:wasmimport extism:host/user tt_socket_open
func ttSocketOpen(uint64) uint64

//go:wasmimport extism:host/user tt_socket_send
func ttSocketSend(uint64) uint64

//go:wasmimport extism:host/user tt_history
func ttHistory(uint64) uint64

// flavour "more" is the same plugin after an update that wants the history too.
var flavour = "account"

type result struct {
	Ok    bool `json:"ok"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func outcome(raw []byte) string {
	var r result
	json.Unmarshal(raw, &r)
	if r.Error != nil {
		return r.Error.Code
	}
	return "ok"
}

func host(fn func(uint64) uint64, v any) []byte {
	b, _ := json.Marshal(v)
	mem := pdk.AllocateBytes(b)
	out := pdk.FindMemory(fn(mem.Offset()))
	return out.ReadBytes()
}

func ok(v any) int32 {
	pdk.OutputJSON(map[string]any{"ok": v})
	return 0
}

func fail(code, detail string) int32 {
	pdk.OutputJSON(map[string]any{"error": map[string]string{"code": code, "detail": detail}})
	return 0
}

type account struct {
	ID       string            `json:"id"`
	Settings map[string]string `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
}

//go:wasmexport info
func info() int32 {
	version, history := "1.0.0", false
	if flavour == "more" {
		version, history = "2.0.0", true
	}
	return ok(map[string]any{
		"id": "dev.typetype.account", "version": version, "api": 1, "name": "Account", "license": "GPL-3.0-only",
		"capabilities": []string{"playback"},
		"network":      map[string]any{"fetch": []string{"api.example.org"}, "sockets": []string{"gateway.example.org"}},
		"account": map[string]any{"history": history, "settings": []map[string]any{{"key": "token", "label": "Token", "type": "secret"},
			{"key": "name", "label": "Name", "type": "string"}}},
	})
}

//go:wasmexport playback
func playback() int32 {
	var req struct {
		Account account `json:"account"`
		Event   struct {
			Session     string `json:"session"`
			State       string `json:"state"`
			Title       string `json:"title"`
			ChannelName string `json:"channelName"`
		} `json:"event"`
	}
	pdk.InputJSON(&req)
	secret := req.Account.Secrets["token"]
	switch req.Event.Title {
	case "log":
		pdk.Log(pdk.LogInfo, "token="+secret)
	case "kv":
		var stored bool
		json.Unmarshal(host(ttKVSet, map[string]any{"key": "k", "value": "t=" + secret}), &stored)
		return ok(map[string]any{"kv": stored})
	case "kv-clean":
		var stored bool
		json.Unmarshal(host(ttKVSet, map[string]any{"key": "k", "value": "fine"}), &stored)
		return ok(map[string]any{"kv": stored})
	case "fail":
		return fail("unavailable", "token "+secret+" refused")
	case "panic":
		panic("token " + secret)
	case "echo":
		return ok(map[string]any{"account": req.Account, "state": req.Event.State})
	case "socket", "socket-evil":
		target := "wss://gateway.example.org/ws"
		if req.Event.Title == "socket-evil" {
			target = "wss://evil.example.net/ws"
		}
		got := outcome(host(ttSocketOpen, map[string]any{"id": "gw", "url": target, "headers": map[string]string{"Authorization": secret}}))
		host(ttKVSet, map[string]any{"key": "open", "value": "open|" + got})
	case "history":
		page := host(ttHistory, map[string]any{"cursor": req.Event.ChannelName, "limit": 2})
		host(ttKVSet, map[string]any{"key": "last", "value": "history|" + string(page)})
	case "session":
		host(ttKVSet, map[string]any{"key": req.Event.State + "-" + req.Event.ChannelName, "value": req.Event.Session})
	case "timer":
		return ok(json.RawMessage(host(ttTimerSet, map[string]any{"id": "beat", "delayMs": 1000})))
	case "record", "":
		host(ttKVSet, map[string]any{"key": "last", "value": req.Event.State + "|" + req.Account.ID + "|" + req.Account.Settings["name"]})
	}
	return ok(map[string]any{})
}

//go:wasmexport socket_message
func socketMessage() int32 {
	var req struct {
		Account account `json:"account"`
		Socket  string  `json:"socket"`
		Text    string  `json:"text"`
		Closed  bool    `json:"closed"`
		Reason  string  `json:"reason"`
	}
	pdk.InputJSON(&req)
	switch {
	case req.Closed:
		host(ttKVSet, map[string]any{"key": "last", "value": "closed|" + req.Reason})
	case req.Text == "hello":
		host(ttSocketSend, map[string]any{"id": req.Socket, "text": "identify:" + req.Account.Secrets["token"]})
	default:
		host(ttKVSet, map[string]any{"key": "last", "value": "socket|" + req.Text})
	}
	return ok(map[string]any{})
}

//go:wasmexport timer
func timer() int32 {
	var req struct {
		Account account `json:"account"`
		Timer   string  `json:"timer"`
	}
	pdk.InputJSON(&req)
	host(ttKVSet, map[string]any{"key": "last", "value": "timer|" + req.Timer + "|" + req.Account.Settings["name"]})
	return ok(map[string]any{})
}

func main() {}
