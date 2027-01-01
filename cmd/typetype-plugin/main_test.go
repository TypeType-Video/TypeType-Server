package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// TestMain keeps compiled modules between the tool runs of these tests: each compile takes seconds under -race.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "typetype-plugin-cache")
	if err != nil {
		panic(err)
	}
	os.Setenv("TYPETYPE_PLUGIN_CACHE", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func buildFixture(t *testing.T) string {
	return buildPlugin(t, "fixture")
}

func buildPlugin(t *testing.T, name string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), name+".wasm")
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-buildvcs=false", "-buildmode=c-shared", "-o", out, ".")
	cmd.Dir = filepath.Join("..", "..", "internal", "plugins", "testdata", name)
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v: %s", err, b)
	}
	return out
}

func TestCommands(t *testing.T) {
	wasm := buildFixture(t)
	cases := []struct {
		args    []string
		out     string
		failure string
	}{
		{args: []string{"validate", wasm}, out: `"id": "dev.typetype.fixture"`},
		{args: []string{"test", wasm}, out: "1 manifest tests passed"},
		{args: []string{"run", wasm, "search", "hello"}, out: `"url": "https://videos.example.org/w/1"`},
		{args: []string{"run", wasm, "search", "notfound"}, failure: "upstream_not_found (upstream)"},
		{args: []string{"run", wasm, "search", "javascript"}, failure: "plugin_invalid_output (plugin)"},
		{args: []string{"run", wasm, "trending"}, failure: "plugin_unsupported (plugin)"},
		{args: []string{"run", wasm, "upload"}, failure: `unknown function "upload"`},
		{args: []string{"lint", wasm}, failure: `unknown command "lint"`},
		{args: []string{"test", filepath.Join(t.TempDir(), "missing.wasm")}, failure: "no such file"},
	}
	for _, c := range cases {
		var stdout, stderr bytes.Buffer
		err := run(c.args, &stdout, &stderr)
		switch {
		case c.failure == "" && err != nil:
			t.Fatalf("%v: %v", c.args, err)
		case c.failure != "" && (err == nil || !strings.Contains(err.Error(), c.failure)):
			t.Fatalf("%v: got %v, want %q", c.args, err, c.failure)
		case !strings.Contains(stdout.String(), c.out):
			t.Fatalf("%v: output %s", c.args, stdout.String())
		}
	}
}

// TestPlaybackForATestAccount sends a playback event the way the server would, and shows that the tool keeps the
// account's secret out of what it prints, like the server keeps it out of its logs.
func TestPlaybackForATestAccount(t *testing.T) {
	wasm := buildPlugin(t, "account")
	const secret = "tool-witness-secret-0b7e"
	acct := filepath.Join(t.TempDir(), "account.json")
	if err := os.WriteFile(acct, []byte(`{"settings":{"name":"me"},"secrets":{"token":"`+secret+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args    []string
		out     string
		failure string
	}{
		{args: []string{"run", "-v", "-account", acct, wasm, "playback", "playing", "https://videos.example.org/w/1", "echo"}, out: `"token": "[secret]"`},
		{args: []string{"run", "-v", "-account", acct, wasm, "playback", "paused", "", "log"}, out: "{}"},
		{args: []string{"run", "-account", acct, wasm, "playback", "playing", "", "fail"}, failure: "token [secret] refused"},
		{args: []string{"run", "-account", acct, wasm, "playback", "playing", "", "timer"}, out: "no_session"},
		{args: []string{"run", wasm, "playback", "rewinding"}, failure: "playing, paused or stopped"},
		{args: []string{"run", buildFixture(t), "playback", "playing"}, failure: "does not receive playback"},
	}
	for _, c := range cases {
		var stdout, stderr bytes.Buffer
		err := run(c.args, &stdout, &stderr)
		if strings.Contains(stdout.String()+stderr.String(), secret) || err != nil && strings.Contains(err.Error(), secret) {
			t.Fatalf("%v printed the secret", c.args[len(c.args)-1])
		}
		switch {
		case c.failure == "" && err != nil:
			t.Fatalf("%v: %v", c.args, err)
		case c.failure != "" && (err == nil || !strings.Contains(err.Error(), c.failure)):
			t.Fatalf("%v: got %v, want %q", c.args, err, c.failure)
		case !strings.Contains(stdout.String(), c.out):
			t.Fatalf("%v: output %s", c.args, stdout.String())
		}
	}
}

// TestSessionAgainstALocalGateway runs a whole session in the tool: the plugin opens its socket to a local plain
// WebSocket server standing in for its approved host, answers the greeting with the user's secret, and the tool
// prints each call without ever printing the secret.
func TestSessionAgainstALocalGateway(t *testing.T) {
	wasm := buildPlugin(t, "account")
	const secret = "session-witness-secret-41d2"
	identified := make(chan string, 1)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := context.Background()
		c.Write(ctx, websocket.MessageText, []byte("hello"))
		if _, b, err := c.Read(ctx); err == nil {
			identified <- string(b)
		}
		c.Write(ctx, websocket.MessageText, []byte("ready"))
		c.Read(ctx)
	}))
	defer gw.Close()
	acct := filepath.Join(t.TempDir(), "account.json")
	if err := os.WriteFile(acct, []byte(`{"secrets":{"token":"`+secret+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"session", "-account", acct, "-gateway", "gateway.example.org=" + gw.Listener.Addr().String(), "-wait", "2s",
		wasm, "playing", "", "socket"}
	if err := run(args, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-identified:
		if got != "identify:"+secret {
			t.Fatalf("the gateway got %q", got)
		}
	default:
		t.Fatalf("the plugin never identified: %s", stdout.String())
	}
	out := stdout.String()
	if strings.Count(out, "socket_message ok") != 2 || !strings.Contains(out, "playback ok") {
		t.Fatalf("calls: %s", out)
	}
	if strings.Contains(out+stderr.String(), secret) {
		t.Fatal("the session printed the secret")
	}
}

func TestAudioOfAFile(t *testing.T) {
	wasm := buildPlugin(t, "ears")
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0xff, 0xfc, 0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c, 0, 0}
	sound := filepath.Join(t.TempDir(), "sound.aac")
	if err := os.WriteFile(sound, bytes.Repeat(frame, 431), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"audio", wasm, sound, "20000"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(stdout.String()); got != `{"mute":[{"startMs":23000,"endMs":25000}]}` {
		t.Fatalf("answer %s", got)
	}
	if err := run([]string{"audio", wasm, wasm}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "not an AAC stream") {
		t.Fatalf("a file that is not sound: %v", err)
	}
	if err := run([]string{"audio", buildPlugin(t, "account"), sound}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "does not hear") {
		t.Fatalf("a plugin that does not hear: %v", err)
	}
}
