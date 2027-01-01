package plugins

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestOnlyAnotherMachineOfTheNetworkIsLocal(t *testing.T) {
	own := []string{"jdbc:postgresql://10.9.8.7/typetype", "redis://10.9.8.7:6379", "http://10.9.8.6", ""}
	ctx := context.Background()
	refused := []string{"127.0.0.1:80", "[::1]:80", "0.0.0.0:80", "169.254.169.254:80", "[fe80::1]:80", "224.0.0.1:80", "8.8.8.8:80",
		"[2606:4700::1111]:80", "[::ffff:127.0.0.1]:80", "[fd00:ec2::254]:80", "100.100.100.200:80", "10.9.8.7:5432", "10.9.8.7:6379", "10.9.8.6:80"}
	mine, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range mine {
		refused = append(refused, net.JoinHostPort(a.(*net.IPNet).IP.String(), "80"))
	}
	for _, a := range refused {
		if err := checkLocal(ctx, a, own); !errors.Is(err, errNotLocal) {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"10.9.8.7:8000", "10.9.8.6:8000", "[fd12::5]:8000", "100.64.0.9:8000"} {
		if err := checkLocal(ctx, a, own); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestLocalAddressesComeFromTheAdmin(t *testing.T) {
	m := Manifest{Network: Network{Local: []string{"setting:service"}}, Settings: []Setting{{Key: "service", Type: SettingList}}}
	p := resolvePolicy(&m, map[string]any{"service": []any{"http://Speech:8000/v1", "10.0.0.9:9000", "10.0.0.9:9000", "speech", "https://speech:1",
		"http://u:p@speech:2", "speech:99999", "*:80", "", "[fd12::5]:8000"}})
	if want := []string{"10.0.0.9:9000", "[fd12::5]:8000", "speech:8000"}; !slices.Equal(p.Local, want) {
		t.Fatalf("addresses %v, want %v", p.Local, want)
	}
	if !p.AllowsLocal("SPEECH:8000") || p.AllowsLocal("speech:8001") || p.AllowsLocal("speech") {
		t.Fatal("only the exact address is approved")
	}
	p.Denied = []string{PermLocal}
	if p.AllowsLocal("speech:8000") {
		t.Fatal("refused by the admin")
	}
	if (Policy{}).Covers(Policy{Local: []string{"speech:8000"}}) {
		t.Fatal("a local address needs the admin")
	}
}

func TestLocalFetchStaysOnItsAddress(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, "http://speech:8000/", http.StatusFound)
		case "/slow":
			time.Sleep(time.Second)
		default:
			b, _ := io.ReadAll(r.Body)
			w.Write([]byte(r.Method + " " + base64.StdEncoding.EncodeToString(b)))
		}
	}))
	defer ts.Close()
	c := newLocalClient(nil)
	c.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
	}}
	p := Policy{Local: []string{"speech:8000"}}
	ctx := context.Background()
	raw := base64.StdEncoding.EncodeToString([]byte{0xff, 0xf1, 0, 1})
	if r := fetchLocal(ctx, c, p, FetchRequest{URL: "http://speech:8000/v1", Method: "POST", BodyBase64: raw}, nil); r.Body != "POST "+raw {
		t.Fatalf("binary body: %+v", r)
	}
	if r := fetchLocal(ctx, c, p, FetchRequest{URL: "http://speech:8000/v1", Method: "put", Body: "x"}, nil); r.Body != "PUT eA==" {
		t.Fatalf("PUT: %+v", r)
	}
	for _, tc := range []struct {
		req  FetchRequest
		code string
	}{
		{FetchRequest{URL: "http://speech:8001/"}, "forbidden_host"},
		{FetchRequest{URL: "http://localhost:8000/"}, "forbidden_host"},
		{FetchRequest{URL: "http://a:b@speech:8000/"}, "bad_url"},
		{FetchRequest{URL: "http://speech:8000/", Method: "TRACE"}, "bad_request"},
		{FetchRequest{URL: "http://speech:8000/", Method: "POST", BodyBase64: "%"}, "bad_request"},
		{FetchRequest{URL: "http://speech:8000/away"}, "redirect"},
		{FetchRequest{URL: "http://speech:8000/slow", TimeoutMs: 50}, "timeout"},
	} {
		if r := fetchLocal(ctx, c, p, tc.req, nil); r.Error == nil || r.Error.Code != tc.code {
			t.Errorf("%+v: %+v", tc.req, r)
		}
	}
	real := newLocalClient(nil)
	p.Local = append(p.Local, ts.Listener.Addr().String())
	if r := fetchLocal(ctx, real, p, FetchRequest{URL: ts.URL}, nil); r.Error == nil || r.Error.Code != "refused_address" {
		t.Fatalf("the server itself, even approved: %+v", r)
	}
	st := &callState{m: &module{env: &env{fetch: newFetcher(""), local: c}}}
	st.m.live.Store(&p)
	if r := st.fetch(ctx, FetchRequest{URL: "http://speech:8000/"}); r.Error == nil || r.Error.Code != "bad_url" {
		t.Fatalf("outside a user's call: %+v", r)
	}
}
