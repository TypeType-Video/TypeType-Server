package plugins

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

var (
	fixtureOnce sync.Map
	fixtureDir  string
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "plugin-fixtures")
	if err != nil {
		panic(err)
	}
	fixtureDir = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fixture builds testdata/fixture for one manifest flavour, once per test binary.
func fixture(t testing.TB, flavour string) []byte {
	t.Helper()
	return build(t, "fixture", flavour)
}

// accountFixture builds testdata/account, the plugin that runs for users.
func accountFixture(t testing.TB) []byte {
	t.Helper()
	return build(t, "account", "account")
}

// greedyFixture is the next version of that plugin, which wants the history too.
func greedyFixture(t testing.TB) []byte {
	t.Helper()
	return build(t, "account", "more")
}

func build(t testing.TB, dir, flavour string) []byte {
	t.Helper()
	v, _ := fixtureOnce.LoadOrStore(dir+"/"+flavour, sync.OnceValues(func() ([]byte, error) {
		out := filepath.Join(fixtureDir, dir+"-"+flavour+".wasm")
		cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-buildvcs=false", "-buildmode=c-shared",
			"-ldflags", "-X main.flavour="+flavour, "-o", out, ".")
		cmd.Dir = filepath.Join("testdata", dir)
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
		if b, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%v: %s", err, b)
		}
		return os.ReadFile(out)
	}))
	b, err := v.(func() ([]byte, error))()
	if err != nil {
		t.Fatalf("build fixture %s: %v", flavour, err)
	}
	return b
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func testRuntime(limits Limits) *Runtime {
	return NewRuntime(limits, &MemoryKV{}, quiet, "", filepath.Join(fixtureDir, "cache"))
}

func loadFixture(t *testing.T, rt *Runtime, flavour string, settings map[string]any) *module {
	t.Helper()
	m, err := rt.Load(context.Background(), fixture(t, flavour), settings)
	if err != nil {
		t.Fatalf("load %s: %v", flavour, err)
	}
	t.Cleanup(func() { m.close(context.Background()) })
	return m
}
