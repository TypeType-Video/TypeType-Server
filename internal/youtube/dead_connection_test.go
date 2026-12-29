package youtube

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// pipeListener hands the server the far end of every connection the client dials.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
}

func (l pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l pipeListener) Close() error   { close(l.done); return nil }
func (l pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

// tunnelled loses everything sent through it once its tunnel is gone, and says nothing about it.
type tunnelled struct {
	net.Conn
	gone *atomic.Bool
}

func (c tunnelled) Write(b []byte) (int, error) {
	if c.gone.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func TestCallsLeaveAConnectionWhoseTunnelIsGone(t *testing.T) {
	cert := httptest.NewUnstartedServer(nil)
	cert.StartTLS()
	pair := cert.TLS.Certificates[0]
	cert.Close()
	synctest.Test(t, func(t *testing.T) {
		l := pipeListener{make(chan net.Conn), make(chan struct{})}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ProtoMajor != 2 {
				t.Errorf("served over %s", r.Proto)
			}
			io.WriteString(w, `{"ok":true}`)
		}), TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, NextProtos: []string{"h2"}}}
		go srv.ServeTLS(l, "", "")
		defer srv.Close()

		hc := newHTTP("")
		tr := hc.Transport.(inflating).next.(*http.Transport)
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		defer tr.CloseIdleConnections()
		var dials int
		first := new(atomic.Bool)
		tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
			near, far := net.Pipe()
			gone := new(atomic.Bool)
			if dials++; dials == 1 {
				gone = first
			}
			l.conns <- far
			return tunnelled{near, gone}, nil
		}
		call := func() error {
			res, err := new(Client).post(t.Context(), hc, Web, "next", []byte("{}"), "")
			if err == nil {
				_, err = io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
			return err
		}
		if err := call(); err != nil {
			t.Fatal(err)
		}
		first.Store(true)
		began := time.Now()
		if err := call(); err != nil {
			t.Errorf("after %s: %v", time.Since(began), err)
		}
		if took := time.Since(began); took > 16*time.Second || dials != 2 {
			t.Errorf("answered after %s over %d connections", took, dials)
		}
	})
}
