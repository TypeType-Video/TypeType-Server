package api

import (
	"net/http"
	"time"

	"typetype.dev/server/internal/httpx"
)

func (s *Server) remoteRoutes(rt *Router) {
	rt.Handle("GET", "/remote/tv/commands", s.authed(s.remoteTVCommands))
	rt.Handle("POST", "/remote/tv/state", s.authed(s.remoteTVState))
	rt.Handle("GET", "/remote/devices", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		httpx.JSON(w, http.StatusOK, s.remote.list(user))
	}))
	rt.Handle("POST", "/remote/devices/{deviceId}/commands", s.authed(s.remoteCommand))
	rt.Handle("GET", "/remote/devices/{deviceId}/events", s.authed(s.remoteWatch))
}

func (s *Server) remoteTVCommands(w http.ResponseWriter, r *http.Request, user string) {
	query := r.URL.Query()
	device := query.Get("deviceId")
	if !remoteDeviceID.MatchString(device) {
		plain(w, r, http.StatusBadRequest, "REMOTE_DEVICE_INVALID")
		return
	}
	commands, gen, ok := s.remote.connect(user, device, query.Get("name"), query.Get("standby") == "true")
	if !ok {
		plain(w, r, http.StatusConflict, "REMOTE_TOO_MANY_TVS")
		return
	}
	defer s.remote.disconnect(user, device, gen)
	stream := openEventStream(w)
	if !stream.send("hello", []byte(`{}`)) {
		return
	}
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case c, open := <-commands:
			if !open || !stream.send("command", c) {
				return
			}
		case <-beat.C:
			if !stream.beat() {
				return
			}
		}
	}
}

func (s *Server) remoteTVState(w http.ResponseWriter, r *http.Request, user string) {
	var st remoteState
	if !decodeOr(w, r, &st, "Invalid request body") {
		return
	}
	if !remoteDeviceID.MatchString(st.DeviceID) {
		plain(w, r, http.StatusBadRequest, "REMOTE_DEVICE_INVALID")
		return
	}
	if !s.remote.publish(user, st) {
		plain(w, r, http.StatusNotFound, "REMOTE_TV_OFFLINE")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) remoteCommand(w http.ResponseWriter, r *http.Request, user string) {
	var c remoteCommand
	if !decodeOr(w, r, &c, "Invalid request body") {
		return
	}
	if !c.valid() {
		plain(w, r, http.StatusBadRequest, "REMOTE_COMMAND_INVALID")
		return
	}
	switch s.remote.send(user, r.PathValue("deviceId"), c) {
	case sendNoTV:
		plain(w, r, http.StatusNotFound, "REMOTE_TV_OFFLINE")
	case sendTooFast:
		plain(w, r, http.StatusTooManyRequests, "REMOTE_TOO_FAST")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) remoteWatch(w http.ResponseWriter, r *http.Request, user string) {
	device := r.PathValue("deviceId")
	ch, first, ok := s.remote.watch(user, device)
	if !ok {
		plain(w, r, http.StatusNotFound, "REMOTE_TV_OFFLINE")
		return
	}
	defer s.remote.unwatch(user, device, ch)
	stream := openEventStream(w)
	if !stream.send("state", first) {
		return
	}
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			if !stream.send(e.name, e.data) || e.name == "gone" {
				return
			}
		case <-beat.C:
			if !stream.beat() {
				return
			}
		}
	}
}

type eventStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func openEventStream(w http.ResponseWriter) eventStream {
	h := w.Header()
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	h.Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	f, _ := w.(http.Flusher)
	return eventStream{w, f}
}

func (e eventStream) send(name string, data []byte) bool {
	if _, err := e.w.Write([]byte("event: " + name + "\ndata: " + string(data) + "\n\n")); err != nil {
		return false
	}
	if e.flusher != nil {
		e.flusher.Flush()
	}
	return true
}

func (e eventStream) beat() bool {
	if _, err := e.w.Write([]byte(": keep-alive\n\n")); err != nil {
		return false
	}
	if e.flusher != nil {
		e.flusher.Flush()
	}
	return true
}
