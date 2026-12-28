package wa_test

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// outageServer runs over in-memory connections, so minutes pass at once under
// synctest.
type outageServer struct {
	fixture    transportFixture
	conns      chan net.Conn
	push       chan waBinary.Node
	down       atomic.Bool
	dials      atomic.Int32
	live, peak atomic.Int32
}

func (s *outageServer) Accept() (net.Conn, error) {
	if conn, ok := <-s.conns; ok {
		return conn, nil
	}
	return nil, net.ErrClosed
}
func (s *outageServer) Close() error   { close(s.conns); return nil }
func (s *outageServer) Addr() net.Addr { return &net.TCPAddr{} }

func (s *outageServer) dial(context.Context, string, string) (net.Conn, error) {
	client, server := net.Pipe()
	s.conns <- server
	return client, nil
}

func (s *outageServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.dials.Add(1)
	if s.down.Load() {
		http.Error(w, "synthetic outage", http.StatusServiceUnavailable)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	s.peak.Store(max(s.peak.Load(), s.live.Add(1)))
	defer s.live.Add(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer, err := ownTransportHandshake(ctx, conn, s.fixture.static, s.fixture.cert)
	if err != nil {
		return
	}
	if peer.write(ctx, waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"t": time.Now().Unix(), "lid": types.NewJID("555444", types.HiddenUserServer)}}) != nil {
		return
	}
	go func() {
		select {
		case n := <-s.push:
			_ = peer.write(ctx, n)
			// Let whatsmeow act on the node before it sees the close.
			time.Sleep(time.Second)
			_ = conn.CloseNow()
		case <-ctx.Done():
		}
	}()
	for {
		n, err := peer.read(ctx)
		if err != nil {
			return
		}
		if n.Tag != "iq" {
			continue
		}
		reply := waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"id": n.Attrs["id"], "type": "result", "from": types.ServerJID}}
		if collection, ok := n.GetOptionalChildByTag("sync", "collection"); ok {
			result := waBinary.Node{Tag: "collection", Attrs: waBinary.Attrs{"name": collection.Attrs["name"], "has_more_patches": "false"}}
			reply.Content = []waBinary.Node{{Tag: "sync", Content: []waBinary.Node{result}}}
		}
		if peer.write(ctx, reply) != nil {
			return
		}
	}
}

func TestSyncFollowComesBackOnline(t *testing.T) {
	failure := func(attrs waBinary.Attrs) waBinary.Node { return waBinary.Node{Tag: "failure", Attrs: attrs} }
	for _, tc := range []struct {
		name         string
		outage       func(*testing.T, *outageServer, *app.App)
		offline      time.Duration // still disconnected after this long
		online       time.Duration // connected again after this long, 0 for never
		dials        int32         // 0 when backoff decides
		dialsOffline int32
	}{
		{name: "reconnect for a send fails", outage: func(t *testing.T, s *outageServer, a *app.App) {
			s.down.Store(true)
			a.WA().Disconnect()
			if err := a.Connect(t.Context(), false, nil); err == nil {
				t.Fatal("connected during the outage")
			}
			s.down.Store(false)
		}, offline: 50 * time.Second, online: time.Minute, dialsOffline: 2, dials: 3},
		{name: "reconnect after code 515 fails", outage: func(_ *testing.T, s *outageServer, _ *app.App) {
			s.down.Store(true)
			s.push <- waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "515"}}
			time.Sleep(time.Second)
			s.down.Store(false)
		}, offline: 50 * time.Second, online: time.Minute, dialsOffline: 2, dials: 3},
		{name: "temporary ban", outage: func(_ *testing.T, s *outageServer, _ *app.App) {
			s.push <- failure(waBinary.Attrs{"reason": "402", "code": "101", "expire": "600"})
		}, offline: 10 * time.Minute, online: 11 * time.Minute, dialsOffline: 1, dials: 2},
		{name: "temporary ban without an end", outage: func(_ *testing.T, s *outageServer, _ *app.App) {
			s.push <- failure(waBinary.Attrs{"reason": "402", "code": "101"})
		}, offline: time.Hour, dialsOffline: 1},
		{name: "outdated client", outage: func(_ *testing.T, s *outageServer, _ *app.App) {
			s.push <- failure(waBinary.Attrs{"reason": "405"})
		}, offline: time.Hour, dialsOffline: 1},
		{name: "whatsmeow is reconnecting too", outage: func(_ *testing.T, s *outageServer, _ *app.App) {
			s.down.Store(true)
			s.push <- waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "503"}}
			time.Sleep(5 * time.Minute)
			s.down.Store(false)
		}, online: 6 * time.Minute},
		{name: "session opened elsewhere", outage: func(t *testing.T, s *outageServer, _ *app.App) {
			s.push <- waBinary.Node{Tag: "stream:error", Content: []waBinary.Node{{Tag: "conflict", Attrs: waBinary.Attrs{"type": "replaced"}}}}
			time.Sleep(5 * time.Second)
			if dials := s.dials.Load(); dials != 2 {
				t.Errorf("%d dials soon after, want 2", dials)
			}
		}, online: 10 * time.Minute, dials: 2},
		{name: "healthy connection", online: 10 * time.Minute, dials: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &outageServer{fixture: newTransportFixture(t)}
			dir := t.TempDir()
			wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
			synctest.Test(t, func(t *testing.T) {
				s.conns, s.push = make(chan net.Conn), make(chan waBinary.Node)
				server := &http.Server{Handler: s, ErrorLog: log.New(io.Discard, "", 0)}
				go func() { _ = server.Serve(s) }()
				a, err := app.New(app.Options{StoreDir: dir})
				if err != nil {
					t.Fatal(err)
				}
				if err := a.OpenWA(); err != nil {
					t.Fatal(err)
				}
				cli := wa.RawClient(a.WA().(*wa.Client))
				cli.MessengerConfig = &whatsmeow.MessengerConfig{WebsocketURL: "ws://localhost", BaseURL: "http://localhost"}
				cli.SetWebsocketHTTPClient(&http.Client{Transport: &http.Transport{DialContext: s.dial, DisableKeepAlives: true}})
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() {
					_, err := a.Sync(ctx, app.SyncOptions{Mode: app.SyncModeFollow})
					done <- err
				}()
				time.Sleep(time.Second)
				start := time.Now()
				if tc.outage != nil {
					tc.outage(t, s, a)
				}
				if tc.offline > 0 {
					time.Sleep(tc.offline - time.Since(start))
					if s.live.Load() != 0 || s.dials.Load() != tc.dialsOffline {
						t.Errorf("after %s: %d live connections, %d dials, want 0 and %d", tc.offline, s.live.Load(), s.dials.Load(), tc.dialsOffline)
					}
				}
				if tc.online > 0 {
					time.Sleep(tc.online - time.Since(start))
					if s.live.Load() != 1 || !a.WA().IsConnected() || tc.dials != 0 && s.dials.Load() != tc.dials {
						t.Errorf("after %s: %d live connections, %d dials, want 1 and %d", tc.online, s.live.Load(), s.dials.Load(), tc.dials)
					}
				}
				if peak := s.peak.Load(); peak != 1 {
					t.Errorf("%d connections at once", peak)
				}
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
				a.Close()
				_ = server.Close()
			})
		})
	}
}
