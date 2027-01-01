package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	extism "github.com/extism/go-sdk"
	"github.com/tetratelabs/wazero"
)

const (
	defaultMaxPages  = 1024
	defaultCallTime  = 10 * time.Second
	defaultInstances = 4
	maxOutputBytes   = 2 << 20
	maxInputBytes    = 64 << 10
	slotWait         = 2 * time.Second
)

// Limits bound every plugin the runtime loads.
type Limits struct {
	MaxPages  uint32
	CallTime  time.Duration
	Instances int
}

func (l Limits) withDefaults() Limits {
	if l.MaxPages == 0 {
		l.MaxPages = defaultMaxPages
	}
	if l.CallTime <= 0 {
		l.CallTime = defaultCallTime
	}
	if l.Instances <= 0 {
		l.Instances = defaultInstances
	}
	return l
}

type env struct {
	fetch   *fetcher
	local   *http.Client
	sockets *dialer
	kv      KV
	log     *slog.Logger
}

// Runtime compiles and runs plugins. Compiled code is shared through one compilation cache.
type Runtime struct {
	limits Limits
	env    *env
	cache  wazero.CompilationCache
}

func NewRuntime(limits Limits, kv KV, log *slog.Logger, proxy, cacheDir string, own ...string) *Runtime {
	extism.SetLogLevel(extism.LogLevelInfo)
	cache := wazero.NewCompilationCache()
	if cacheDir != "" {
		if c, err := wazero.NewCompilationCacheWithDir(cacheDir); err == nil {
			cache = c
		} else {
			log.Warn("plugin_compile_cache", "err", err)
		}
	}
	return &Runtime{limits: limits.withDefaults(), env: &env{fetch: newFetcher(proxy), local: newLocalClient(own), sockets: newDialer(proxy), kv: kv, log: log}, cache: cache}
}

// module is one loaded plugin version: its compiled code, its idle instances and its call budget.
type module struct {
	ref      Ref
	manifest *Manifest
	live     atomic.Pointer[Policy]
	compiled *extism.CompiledPlugin
	idle     chan *extism.Plugin
	slots    chan struct{}
	limits   Limits
	env      *env
	logLines *window
	kvWrites *window
}

func (m *module) kvPrefix() string { return "plugin:" + m.ref.ID + ":" }

func (rt *Runtime) compile(ctx context.Context, wasm []byte, config map[string]string) (*extism.CompiledPlugin, error) {
	manifest := extism.Manifest{
		Wasm:    []extism.Wasm{extism.WasmData{Data: wasm}},
		Memory:  &extism.ManifestMemory{MaxPages: rt.limits.MaxPages, MaxHttpResponseBytes: 0, MaxVarBytes: 64 << 10},
		Config:  config,
		Timeout: uint64(rt.limits.CallTime.Milliseconds()),
	}
	cfg := extism.PluginConfig{EnableWasi: true, RuntimeConfig: wazero.NewRuntimeConfig().WithCompilationCache(rt.cache).WithCloseOnContextDone(true)}
	return extism.NewCompiledPlugin(ctx, manifest, cfg, hostFunctions())
}

// Load compiles wasm, asks it for its manifest, and returns the module ready to call with the given settings.
func (rt *Runtime) Load(ctx context.Context, wasm []byte, settings map[string]any) (*module, error) {
	probe, err := rt.compile(ctx, wasm, nil)
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}
	m := rt.newModule(probe, &Manifest{ID: "unknown", Version: "0.0.0"}, Policy{})
	var man Manifest
	cerr := m.call(ctx, FnInfo, struct{}{}, &man)
	m.close(ctx)
	if cerr != nil {
		return nil, fmt.Errorf("info: %s: %s", cerr.Code, cerr.Detail)
	}
	if err := man.Validate(); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	compiled, err := rt.compile(ctx, wasm, configOf(&man, settings))
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}
	return rt.newModule(compiled, &man, resolvePolicy(&man, settings)), nil
}

func (rt *Runtime) newModule(c *extism.CompiledPlugin, man *Manifest, p Policy) *module {
	m := &module{ref: man.Ref(), manifest: man, compiled: c, limits: rt.limits, env: rt.env,
		idle: make(chan *extism.Plugin, rt.limits.Instances), slots: make(chan struct{}, rt.limits.Instances),
		logLines: &window{n: logLinesPerMin}, kvWrites: &window{n: kvWritesPerMin}}
	m.live.Store(&p)
	return m
}

// policy is what the module may do now; the admin can take a permission back while calls run.
func (m *module) policy() Policy { return *m.live.Load() }

func (m *module) deny(permissions []string) {
	p := m.policy()
	p.Denied = permissions
	m.live.Store(&p)
}

// configOf turns settings into the string config plugins read: lists as JSON arrays, the rest as text.
func configOf(m *Manifest, settings map[string]any) map[string]string {
	out := map[string]string{}
	for _, s := range m.Settings {
		v, ok := settings[s.Key]
		if !ok {
			v = s.Default
		}
		switch t := v.(type) {
		case nil:
		case string:
			out[s.Key] = t
		default:
			b, _ := json.Marshal(t)
			out[s.Key] = string(b)
		}
	}
	return out
}

func (m *module) instance(ctx context.Context) (*extism.Plugin, error) {
	select {
	case p := <-m.idle:
		return p, nil
	default:
	}
	return m.compiled.Instance(ctx, extism.PluginInstanceConfig{ModuleConfig: wazero.NewModuleConfig()})
}

// call runs fn with in and decodes its result into out. Any trap, timeout or bad output becomes an *Error and the
// instance that produced it is thrown away.
func (m *module) call(ctx context.Context, fn string, in, out any) *Error {
	return m.callWith(ctx, fn, in, out, &callState{m: m})
}

func (m *module) callWith(ctx context.Context, fn string, in, out any, st *callState) *Error {
	wait, cancel := context.WithTimeout(ctx, slotWait)
	select {
	case m.slots <- struct{}{}:
		cancel()
	case <-wait.Done():
		cancel()
		if errors.Is(ctx.Err(), context.Canceled) {
			return callerGone(m.ref, fn)
		}
		return pluginErr(m.ref, fn, CodeTimeout, fmt.Sprintf("all %d instances busy", cap(m.slots)))
	}
	defer func() { <-m.slots }()
	input, _ := json.Marshal(in)
	if len(input) > st.inputLimit() {
		return pluginErr(m.ref, fn, CodeBadInput, "input too large")
	}
	inst, err := m.instance(ctx)
	if err != nil {
		return pluginErr(m.ref, fn, CodeError, "instance: "+err.Error())
	}
	inst.SetLogger(m.logger(m.env.log, st))
	callCtx, stop := context.WithTimeout(context.WithValue(ctx, callKey{}, st), m.limits.CallTime)
	defer stop()
	_, raw, err := inst.CallWithContext(callCtx, fn, input)
	if err != nil {
		inst.Close(context.Background())
		switch {
		case errors.Is(callCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
			return pluginErr(m.ref, fn, CodeTimeout, fmt.Sprintf("no answer within %s", m.limits.CallTime))
		case errors.Is(ctx.Err(), context.Canceled):
			return callerGone(m.ref, fn)
		case ctx.Err() != nil:
			return pluginErr(m.ref, fn, CodeTimeout, "request deadline passed")
		case strings.Contains(err.Error(), "unknown function"):
			return pluginErr(m.ref, fn, CodeUnsupported, "function not exported")
		}
		return pluginErr(m.ref, fn, CodeError, "trap: "+err.Error())
	}
	select {
	case m.idle <- inst:
	default:
		inst.Close(context.Background())
	}
	return decode(m.ref, fn, raw, out)
}

func decode(ref Ref, fn string, raw []byte, out any) *Error {
	if len(raw) > maxOutputBytes {
		return pluginErr(ref, fn, CodeInvalidOutput, fmt.Sprintf("output over %d bytes", maxOutputBytes))
	}
	var env struct {
		Ok    json.RawMessage `json:"ok"`
		Error *PluginReport   `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return pluginErr(ref, fn, CodeInvalidOutput, "output is not a JSON response: "+err.Error())
	}
	switch {
	case env.Error != nil:
		return fromReport(ref, fn, env.Error)
	case len(env.Ok) == 0 || string(env.Ok) == "null":
		return pluginErr(ref, fn, CodeInvalidOutput, "output has neither ok nor error")
	}
	if err := json.Unmarshal(env.Ok, out); err != nil {
		return pluginErr(ref, fn, CodeInvalidOutput, "ok: "+err.Error())
	}
	return nil
}

func (m *module) close(ctx context.Context) {
	for {
		select {
		case p := <-m.idle:
			p.Close(ctx)
		default:
			m.compiled.Close(ctx)
			return
		}
	}
}
