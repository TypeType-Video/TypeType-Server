// Command typetype-plugin checks and runs a TypeType plugin with the same engine and limits as the server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"typetype.dev/server/internal/plugins"
)

const usage = `usage:
  typetype-plugin protocol
  typetype-plugin validate [flags] plugin.wasm
  typetype-plugin test [flags] plugin.wasm
  typetype-plugin run [flags] plugin.wasm search <query> [page]
  typetype-plugin run [flags] plugin.wasm video <url>
  typetype-plugin run [flags] plugin.wasm channel <url> [page]
  typetype-plugin run [flags] plugin.wasm comments <url> [page]
  typetype-plugin run [flags] plugin.wasm trending [page]
  typetype-plugin run [flags] plugin.wasm resolve <url>
  typetype-plugin run [flags] plugin.wasm playback <playing|paused|stopped> [video url] [title]
  typetype-plugin session [flags] plugin.wasm <playing|paused|stopped> [video url] [title]
  typetype-plugin audio [flags] plugin.wasm <sound.aac> [start in ms]

TYPETYPE_PLUGIN_CACHE names a directory that keeps compiled modules between runs.

flags:
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errors.New("missing command")
	}
	if args[0] == "protocol" {
		plugins.Reference(stdout)
		return nil
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage); fs.PrintDefaults() }
	settingsPath := fs.String("settings", "", "JSON file with the plugin settings, as an admin would set them")
	verbose := fs.Bool("v", false, "print the plugin logs; logs of calls made for an account are never printed")
	accountPath := fs.String("account", "", `JSON file with {"settings": {...}, "secrets": {...}}, as a user would fill them in`)
	gateway := fs.String("gateway", "", "session: host=127.0.0.1:port sends the sockets of an approved host to a local plain WebSocket server")
	history := fs.String("history", "", "session: JSON file with a list of history items, newest first, that tt_history reads")
	vtt := fs.String("captions", "", "audio: WebVTT file with automatic YouTube captions, that tt_captions reads")
	wait := fs.Duration("wait", 30*time.Second, "session: how long to keep the session open for sockets and timers")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fs.Usage()
		return errors.New("missing plugin.wasm")
	}
	wasm, err := os.ReadFile(rest[0])
	if err != nil {
		return err
	}
	settings, err := readSettings(*settingsPath)
	if err != nil {
		return err
	}
	level := slog.LevelError
	if *verbose {
		level = slog.LevelInfo
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	ctx := context.Background()
	if args[0] == "session" || args[0] == "audio" {
		acct, err := readAccount(*accountPath)
		if err != nil {
			return err
		}
		if args[0] == "audio" {
			return audio(ctx, wasm, settings, acct, rest[1:], *vtt, log, stdout, stderr)
		}
		return session(ctx, wasm, settings, acct, *gateway, *history, *wait, rest[1:], log, stdout)
	}
	rt := plugins.NewRuntime(plugins.Limits{}, &plugins.MemoryKV{}, log, "", os.Getenv("TYPETYPE_PLUGIN_CACHE"))
	started := time.Now()
	p, err := plugins.Open(ctx, rt, wasm, settings)
	if err != nil {
		return err
	}
	defer p.Close()
	fmt.Fprintf(stderr, "loaded %s %s in %s\n", p.Ref().ID, p.Ref().Version, time.Since(started).Round(time.Millisecond))
	switch args[0] {
	case "validate":
		return printJSON(stdout, map[string]any{"manifest": p.Manifest(), "network": p.Policy()})
	case "test":
		if err := p.Test(ctx); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%d manifest tests passed\n", len(p.Manifest().Tests))
		return nil
	case "run":
		acct, err := readAccount(*accountPath)
		if err != nil {
			return err
		}
		return call(ctx, p, acct, rest[1:], stdout, stderr)
	}
	fs.Usage()
	return fmt.Errorf("unknown command %q", args[0])
}

func readSettings(path string) (map[string]any, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	return out, nil
}

// readAccount reads the test account; the plugin knows it by a fixed id, as it would know a user by an opaque one.
func readAccount(path string) (plugins.AccountRef, error) {
	acct := plugins.AccountRef{ID: "test-account", Settings: map[string]string{}, Secrets: map[string]string{}}
	if path == "" {
		return acct, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return acct, err
	}
	if err := json.Unmarshal(b, &acct); err != nil {
		return acct, fmt.Errorf("account: %w", err)
	}
	acct.ID = "test-account"
	return acct, nil
}

func call(ctx context.Context, p *plugins.Plugin, acct plugins.AccountRef, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("missing function")
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	started := time.Now()
	var out any
	var perr *plugins.Error
	switch args[0] {
	case plugins.FnSearch:
		out, perr = p.Search(ctx, arg(1), arg(2))
	case plugins.FnVideo:
		out, perr = p.Video(ctx, arg(1))
	case plugins.FnChannel:
		out, perr = p.Channel(ctx, arg(1), arg(2))
	case plugins.FnComments:
		out, perr = p.Comments(ctx, arg(1), arg(2))
	case plugins.FnTrending:
		out, perr = p.Trending(ctx, arg(1))
	case "resolve":
		out = map[string]string{"kind": p.Resolve(ctx, arg(1))}
	case plugins.FnPlayback:
		ev, err := playbackEvent(args[1:])
		if err != nil {
			return err
		}
		out, perr = p.PlaybackOnce(ctx, acct, ev)
	default:
		return fmt.Errorf("unknown function %q", args[0])
	}
	fmt.Fprintf(stderr, "%s took %s\n", args[0], time.Since(started).Round(time.Millisecond))
	if perr != nil {
		return fmt.Errorf("%s (%s): %s", perr.Code, perr.Source, perr.Detail)
	}
	return printJSON(stdout, out)
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
