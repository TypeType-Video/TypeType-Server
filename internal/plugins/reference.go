package plugins

import (
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
)

type refFunction struct {
	name, capability string
	in, out          any
}

var refFunctions = []refFunction{
	{FnInfo, "always", nil, Manifest{}},
	{FnSearch, FnSearch, SearchRequest{}, SearchPage{}},
	{FnVideo, FnVideo, URLRequest{}, Video{}},
	{FnChannel, FnChannel, URLRequest{}, Channel{}},
	{FnComments, FnComments, URLRequest{}, CommentPage{}},
	{FnTrending, FnTrending, PageRequest{}, VideoPage{}},
	{FnResolveURL, "optional", URLRequest{}, Resolved{}},
	{FnPlayback, FnPlayback, PlaybackRequest{}, nil},
	{FnAudio, FnAudio, AudioRequest{}, AudioAnswer{}},
	{FnSocketMessage, "a socket it opened", SocketMessage{}, nil},
	{FnTimer, "a timer it set", TimerRequest{}, nil},
}

var refAccountHost = []refFunction{
	{"tt_socket_open", "", SocketOpen{}, HostResult{}},
	{"tt_socket_send", "", SocketSend{}, HostResult{}},
	{"tt_socket_close", "", Handle{}, HostResult{}},
	{"tt_timer_set", "", TimerSet{}, HostResult{}},
	{"tt_timer_clear", "", Handle{}, HostResult{}},
	{"tt_history", "", HistoryRequest{}, HistoryPage{}},
	{"tt_captions", "", CaptionsRequest{}, CaptionsPage{}},
}

var refTypes = []any{
	Manifest{}, Network{}, Setting{}, Test{}, SearchRequest{}, URLRequest{}, PageRequest{}, SearchPage{}, VideoPage{},
	VideoItem{}, ChannelItem{}, Video{}, Streams{}, StreamFile{}, Subtitle{}, Channel{}, CommentPage{}, Comment{},
	Resolved{}, PluginReport{}, FetchRequest{}, FormField{}, FetchResponse{}, KVSet{}, Account{}, AccountRef{}, PlaybackRequest{},
	PlaybackEvent{}, SocketMessage{}, TimerRequest{}, SocketOpen{}, SocketSend{}, TimerSet{}, Handle{}, HostResult{},
	HistoryRequest{}, HistoryPage{}, HistoryItem{}, AudioRequest{}, AudioClip{}, AudioAnswer{}, Moment{},
	CaptionsRequest{}, CaptionsPage{}, CaptionWord{},
}

// Reference writes the protocol reference in Markdown from the types the server decodes, so the published
// reference cannot drift from the code.
func Reference(w io.Writer) {
	fmt.Fprintf(w, "## Functions\n\nProtocol version %d. Each export reads one JSON object and writes `{\"ok\": result}` or `{\"error\": PluginReport}`.\n\n", API)
	fmt.Fprintln(w, "| Export | Declared by | Input | Result |\n| --- | --- | --- | --- |")
	for _, f := range refFunctions {
		in := "nothing"
		if f.in != nil {
			in = refName(reflect.TypeOf(f.in))
		}
		out := "ignored"
		if f.out != nil {
			out = refName(reflect.TypeOf(f.out))
		}
		fmt.Fprintf(w, "| `%s` | %s | %s | %s |\n", f.name, f.capability, in, out)
	}
	fmt.Fprint(w, "\n## Account host functions\n\nOnly while the plugin runs for a user, in namespace `"+hostNamespace+"`.\n\n")
	fmt.Fprintln(w, "| Import | Input | Result |\n| --- | --- | --- |")
	for _, f := range refAccountHost {
		fmt.Fprintf(w, "| `%s` | %s | %s |\n", f.name, refName(reflect.TypeOf(f.in)), refName(reflect.TypeOf(f.out)))
	}
	fmt.Fprintln(w, "\n## Values")
	values := [][2]string{
		{"Capabilities", strings.Join(Capabilities, ", ")},
		{"Setting types", strings.Join([]string{SettingString, SettingList, SettingBool}, ", ")},
		{"Account setting types", strings.Join([]string{SettingString, SettingBool, SettingSecret}, ", ")},
		{"Playback states", strings.Join([]string{StatePlaying, StatePaused, StateStopped}, ", ")},
		{"Report codes", strings.Join([]string{ReportNotFound, ReportBlocked, ReportUnavailable, ReportBadInput, ReportUnsupported}, ", ")},
		{"Stream file kinds", strings.Join([]string{FileMuxed, FileVideo, FileAudio}, ", ")},
		{"Permissions", strings.Join(permissions, ", ")},
		{"History errors", strings.Join(historyErrors, ", ")},
		{"Link kinds", strings.Join([]string{KindVideo, KindChannel, KindUnknown}, ", ")},
	}
	fmt.Fprintln(w, "\n| Name | Values |\n| --- | --- |")
	for _, v := range values {
		fmt.Fprintf(w, "| %s | `%s` |\n", v[0], strings.ReplaceAll(v[1], ", ", "`, `"))
	}
	fmt.Fprintln(w, "\n## Limits\n\n| Limit | Value |\n| --- | --- |")
	limits := [][2]string{
		{"Time per call", refDuration(defaultCallTime)},
		{"Memory per instance", fmt.Sprintf("%d MiB", defaultMaxPages*64/1024)},
		{"Instances per plugin", fmt.Sprint(defaultInstances)},
		{"Requests per call", fmt.Sprint(maxFetchesPerCall)},
		{"Requests per batch", fmt.Sprint(maxFetchBatch)},
		{"Time per request", refDuration(fetchTimeout)},
		{"Response size", fmt.Sprintf("%d MiB", maxFetchBytes>>20)},
		{"Redirects", fmt.Sprint(maxRedirects)},
		{"Store key length", fmt.Sprint(maxKVKey)},
		{"Store value size", fmt.Sprintf("%d KiB", maxKVValue>>10)},
		{"Store lifetime", fmt.Sprintf("%s by default, %s at most", refDuration(defaultKVTTL), refDuration(maxKVTTL))},
		{"Store writes", fmt.Sprintf("%d per minute", kvWritesPerMin)},
		{"Hosts per network list", fmt.Sprint(maxHosts)},
		{"Settings", fmt.Sprint(maxSettings)},
		{"Account fields", fmt.Sprint(maxAccountFields)},
		{"Manifest tests", fmt.Sprint(maxTests)},
		{"Sockets per user", fmt.Sprint(maxSocketsPerUser)},
		{"Sockets per plugin", fmt.Sprint(maxSocketsPerPlugin)},
		{"Socket message sent", fmt.Sprintf("%d KiB", maxSendFrame>>10)},
		{"Socket message delivered", fmt.Sprintf("%d KiB, larger ones arrive as tooLarge", maxSocketFrame>>10)},
		{"Socket messages", fmt.Sprintf("%d received and %d sent per minute", framesPerMinute, sendsPerMinute)},
		{"Socket reopen", fmt.Sprintf("%s after the far end drops one, doubling up to %d min while they keep dropping", refDuration(reopenBase), reopenMax/time.Minute)},
		{"Timers per user", fmt.Sprint(maxTimers)},
		{"Timer delay", fmt.Sprintf("%s to %d min", refDuration(minTimerDelay), maxTimerDelay/time.Minute)},
		{"History page", fmt.Sprintf("%d items by default, %d at most", defaultHistoryPage, maxHistoryPage)},
		{"History pages", fmt.Sprintf("%d per user and %d per plugin each minute", historyPerUserMin, historyPerMin)},
		{"Sound pieces", fmt.Sprintf("%d per user and %d per plugin each minute, %d at once", audioPerUserMin, audioPerMin, audioAtOnce)},
		{"Moments per answer", fmt.Sprint(maxMoments)},
		{"Pause after the sound fails", fmt.Sprintf("%d failures in a row, then %d min, doubling up to %d min", deafAfter, deafBase/time.Minute, deafMax/time.Minute)},
		{"Local request body", fmt.Sprintf("%d MiB", maxLocalBody>>20)},
		{"Playback reminder", fmt.Sprintf("every %d min while nothing changes", resendEvery/time.Minute)},
		{"Stopped after silence", fmt.Sprintf("%d min", stopAfter/time.Minute)},
		{"Session idle", fmt.Sprintf("%d min", sessionIdle/time.Minute)},
	}
	for _, l := range limits {
		fmt.Fprintf(w, "| %s | %s |\n", l[0], l[1])
	}
	fmt.Fprintln(w, "\n## Types\n\nA field marked optional may be left out; every other field must be present.")
	for _, v := range refTypes {
		t := reflect.TypeOf(v)
		fmt.Fprintf(w, "\n### %s\n\n| Field | Type | Required |\n| --- | --- | --- |\n", t.Name())
		refFields(w, t)
	}
}

func refFields(w io.Writer, t reflect.Type) {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			refFields(w, f.Type)
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		required := "yes"
		if strings.Contains(opts, "omitempty") {
			required = "optional"
		}
		fmt.Fprintf(w, "| `%s` | %s | %s |\n", name, refName(f.Type), required)
	}
}

func refDuration(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%d h", d/time.Hour)
	}
	return fmt.Sprintf("%d s", d/time.Second)
}

func refName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Int, reflect.Int32, reflect.Int64, reflect.Uint32:
		return "integer"
	case reflect.Slice:
		return "list of " + refName(t.Elem())
	case reflect.Map:
		return "object of " + refName(t.Elem())
	case reflect.Pointer:
		return refName(t.Elem())
	case reflect.Interface:
		return "any JSON"
	case reflect.Struct:
		return "[" + t.Name() + "](#" + strings.ToLower(t.Name()) + ")"
	}
	return t.String()
}
