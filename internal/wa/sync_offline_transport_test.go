package wa_test

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	refuse     atomic.Pointer[waBinary.Node] // the answer to every login, nil lets it in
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
	if refusal := s.refuse.Load(); refusal != nil {
		_ = peer.write(ctx, *refusal)
		time.Sleep(time.Second)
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

// supervisedOptions are those of a long-running sync that something else watches.
// --stale-threshold turns whatsmeow's own reconnect off.
func supervisedOptions() app.SyncOptions {
	return app.SyncOptions{
		Mode: app.SyncModeFollow, StaleThreshold: 2 * time.Minute, MaxReconnect: 0, DownloadMedia: true,
		RefreshContacts: true, RefreshGroups: true, WarnNoLimits: true,
		WebhookURL: "http://127.0.0.1:1/events", WebhookSecret: "secret", WebhookAllowPrivate: true, WebhookEvents: app.SyncWebhookEventSet{app.SyncWebhookEventMessage: true, app.SyncWebhookEventReceipt: true},
	}
}

// followServer runs sync against s, as wacli does, until act returns.
func followServer(t *testing.T, s *outageServer, opts app.SyncOptions, act func(t *testing.T, a *app.App, done <-chan error)) {
	t.Helper()
	s.fixture = newTransportFixture(t)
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
		done, ended := make(chan error, 1), make(chan struct{})
		go func() {
			_, err := a.Sync(ctx, opts)
			done <- err
			close(ended)
		}()
		time.Sleep(time.Second)
		act(t, a, done)
		if peak := s.peak.Load(); peak != 1 {
			t.Errorf("%d connections at once", peak)
		}
		cancel()
		<-ended
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		default:
		}
		a.Close()
		_ = server.Close()
	})
}

// stderrFile is what the process prints: a pipe would stop synctest's clock.
func stderrFile(t *testing.T) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = stderr; _ = f.Close() })
	return func() string {
		text, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
}

func TestRefusedLogins(t *testing.T) {
	const unknown = "WhatsApp refused the login (%s: unknown error). Next attempt in about 1m0s, then less often, down to once an hour."
	failure := func(code string, attrs ...string) waBinary.Node {
		n := waBinary.Node{Tag: "failure", Attrs: waBinary.Attrs{"reason": code}}
		for i := 0; i < len(attrs); i += 2 {
			n.Attrs[attrs[i]] = attrs[i+1]
		}
		return n
	}
	type refusal struct {
		name    string
		node    waBinary.Node
		minutes []int // when each login of the first hour goes out, about
		said    string
		ends    bool
	}
	cases := []refusal{
		{name: "401", node: failure("401"), ends: true},
		{name: "403", node: failure("403"), ends: true},
		{name: "406", node: failure("406"), ends: true},
		{name: "405", node: failure("405"), said: "WhatsApp refused the login (405: client is out of date). Update wacli, then restart sync."},
		{name: "409", node: failure("409"), said: "WhatsApp refused the login (409: client user agent was rejected). Not retrying until restarted."},
	}
	const ban = "WhatsApp refused the login (402: account temporarily banned, 101: you sent too many messages to people who don't have you in their address books). "
	cases = append(cases, refusal{name: "402 for 20 minutes", node: failure("402", "code", "101", "expire", "1200"), minutes: []int{20, 40}, said: ban + "Next attempt when the ban ends, in 20m0s."})
	// whatsmeow turns the last two into -292 years and 0.29 seconds.
	for _, expire := range []string{"0", "-1", "9300000000", "18446744074"} {
		cases = append(cases, refusal{name: "402 expire " + expire, node: failure("402", "code", "101", "expire", expire), said: ban + "Not retrying until restarted."})
	}
	for _, code := range []string{"400", "411", "415", "418", "428", "429", "440", "463", "501"} {
		cases = append(cases, refusal{name: code, node: failure(code), minutes: []int{1, 3, 7, 15, 31}, said: fmt.Sprintf(unknown, code)})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stderr := stderrFile(t)
			s := &outageServer{}
			followServer(t, s, supervisedOptions(), func(t *testing.T, a *app.App, done <-chan error) {
				start := time.Now()
				s.refuse.Store(&tc.node)
				s.push <- tc.node
				var minutes []int
				for before := s.dials.Load(); time.Since(start) < time.Hour; {
					time.Sleep(time.Second)
					if n := s.dials.Load(); n != before {
						before = n
						minutes = append(minutes, int(time.Since(start).Round(time.Minute).Minutes()))
					}
				}
				near := func(got, want int) bool { return got == want || got == want+1 }
				if !slices.EqualFunc(minutes, tc.minutes, near) {
					t.Errorf("logins at minutes %v, want about %v", minutes, tc.minutes)
				}
				if (len(done) == 1) != tc.ends || s.live.Load() != 0 {
					t.Errorf("ended = %v, %d live connections", len(done) == 1, s.live.Load())
				}
				if n := strings.Count(stderr(), "WhatsApp refused the login"); tc.said == "" && n != 0 || tc.said != "" && (n != 1 || !strings.Contains(stderr(), "\n"+tc.said+"\n")) {
					t.Errorf("said %d times, want %q once:\n%s", n, tc.said, stderr())
				}
				if tc.minutes == nil {
					return
				}
				// WhatsApp lets it in again, and the next refusal starts over.
				s.refuse.Store(nil)
				time.Sleep(time.Hour)
				if s.live.Load() != 1 || !a.WA().IsConnected() {
					t.Fatal("offline an hour after WhatsApp accepts the login")
				}
				before := s.dials.Load()
				s.refuse.Store(new(failure("400")))
				s.push <- failure("400")
				time.Sleep(4*time.Minute + 30*time.Second)
				if n := s.dials.Load() - before; n != 2 {
					t.Errorf("%d logins in the 4 minutes after a good one, want 2", n)
				}
				if n := strings.Count(stderr(), "WhatsApp refused the login"); n != 2 {
					t.Errorf("said %d times, want again after a good login:\n%s", n, stderr())
				}
			})
		})
	}
}

// --max-reconnect counts from the first refusal to the next good login.
func TestMaxReconnectCoversRefusedLogins(t *testing.T) {
	failure := func(code, expire string) *waBinary.Node {
		return &waBinary.Node{Tag: "failure", Attrs: waBinary.Attrs{"reason": code, "code": "101", "expire": expire}}
	}
	const ban = "402: account temporarily banned, 101: you sent too many messages to people who don't have you in their address books"
	for _, tc := range []struct {
		name   string
		node   *waBinary.Node
		limit  time.Duration
		logins int32 // after the first refusal, 0 when not counted
		reason string
		said   string
	}{
		{"400", failure("400", ""), 5 * time.Minute, 2, "400: unknown error", "Next attempt in about 1m0s, then less often. Without a login, sync stops in 5m0s."},
		{"400 without time to retry", failure("400", ""), 20 * time.Second, 0, "400: unknown error", "Without a login, sync stops in 20s."},
		{"405", failure("405", ""), 5 * time.Minute, 0, "405: client is out of date", "Update wacli, then restart sync. Without a login, sync stops in 5m0s."},
		{"409", failure("409", ""), 5 * time.Minute, 0, "409: client user agent was rejected", "Not retrying until restarted. Without a login, sync stops in 5m0s."},
		{"ban of 2 minutes", failure("402", "120"), 5 * time.Minute, 2, ban, "Next attempt when the ban ends, in 2m0s. Without a login, sync stops in 5m0s."},
		{"ban of a day", failure("402", "86400"), 5 * time.Minute, 0, ban, "The ban ends in 24h0m0s. Without a login, sync stops in 5m0s."},
		{"503", failure("503", ""), 5 * time.Minute, -1, "", ""},
	} {
		for _, start := range []string{"at the first login", "later"} {
			t.Run(tc.name+"/"+start, func(t *testing.T) {
				stderr := stderrFile(t)
				s := &outageServer{}
				opts := supervisedOptions()
				opts.MaxReconnect = tc.limit
				if start == "at the first login" {
					s.refuse.Store(tc.node)
					opts.AfterConnect = func(context.Context) error { time.Sleep(10 * time.Second); return nil }
				}
				followServer(t, s, opts, func(t *testing.T, _ *app.App, done <-chan error) {
					began := time.Now().Add(-time.Second)
					if start == "later" {
						time.Sleep(10 * time.Minute)
						s.refuse.Store(tc.node)
						began = time.Now()
						s.push <- *tc.node
					}
					before := s.dials.Load()
					select {
					case err := <-done:
						// A lost connection is noticed when the server closes it, a second later.
						if took := time.Since(began); took < tc.limit || took > tc.limit+2*time.Second {
							t.Errorf("stopped after %s, want %s", took, tc.limit)
						}
						want := "could not reconnect after " + tc.limit.String() + ": context deadline exceeded"
						if tc.reason != "" {
							want = "could not reconnect after " + tc.limit.String() + ": WhatsApp refused the login (" + tc.reason + ")"
						}
						if err == nil || err.Error() != want {
							t.Errorf("err = %v, want %s", err, want)
						}
					case <-time.After(time.Hour):
						t.Error("still trying an hour later")
					}
					if n := s.dials.Load() - before; tc.logins >= 0 && n != tc.logins {
						t.Errorf("%d logins after the first refusal, want %d", n, tc.logins)
					}
					// After a 503 whatsmeow keeps dialing until the client closes.
					s.refuse.Store(nil)
					time.Sleep(time.Minute)
				})
				said := "WhatsApp refused the login (" + tc.reason + "). " + tc.said + "\n"
				if start == "at the first login" { // Said 11 seconds later, when sync has started.
					said = fmt.Sprintf("Without a login, sync stops in %s.\n", tc.limit-11*time.Second)
				}
				if tc.said != "" && strings.Count(stderr(), said) != 1 {
					t.Errorf("want once %q:\n%s", said, stderr())
				}
			})
		}
	}
}

// Each outage has the whole --max-reconnect, and a connection that works is
// never closed, whoever opened it.
func TestMaxReconnectLeavesGoodLoginAlone(t *testing.T) {
	failure := func(code string) *waBinary.Node {
		return &waBinary.Node{Tag: "failure", Attrs: waBinary.Attrs{"reason": code}}
	}
	for name, outage := range map[string]func(*testing.T, *outageServer, *app.App){
		"refused for less than the limit": func(_ *testing.T, s *outageServer, _ *app.App) {
			s.refuse.Store(failure("400"))
			s.push <- *failure("400")
			time.Sleep(2 * time.Minute)
			s.refuse.Store(nil)
			time.Sleep(2*time.Minute + 30*time.Second)
		},
		"another command logs in after a refusal": func(t *testing.T, s *outageServer, a *app.App) {
			s.push <- *failure("409")
			time.Sleep(4 * time.Minute)
			if err := a.Connect(t.Context(), false, nil); err != nil {
				t.Fatal(err)
			}
		},
		"another command reconnects first": func(t *testing.T, _ *outageServer, a *app.App) {
			a.WA().Disconnect()
			if err := a.Connect(t.Context(), false, nil); err != nil {
				t.Fatal(err)
			}
		},
		"whatsmeow reconnects": func(_ *testing.T, s *outageServer, _ *app.App) {
			s.down.Store(true)
			s.push <- waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "503"}}
			time.Sleep(4 * time.Minute)
			s.down.Store(false)
			time.Sleep(50 * time.Second)
		},
		"code 515": func(_ *testing.T, s *outageServer, _ *app.App) {
			s.push <- waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "515"}}
			time.Sleep(5 * time.Second)
		},
		"reconnect after code 515 fails": func(_ *testing.T, s *outageServer, _ *app.App) {
			s.down.Store(true)
			s.push <- waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "515"}}
			time.Sleep(4 * time.Minute)
			s.down.Store(false)
			time.Sleep(time.Minute)
		},
	} {
		for kind, opts := range map[string]app.SyncOptions{"defaults": {Mode: app.SyncModeFollow}, "supervised": supervisedOptions()} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				opts.MaxReconnect = 5 * time.Minute
				s := &outageServer{}
				followServer(t, s, opts, func(t *testing.T, a *app.App, done <-chan error) {
					for i := range 3 {
						outage(t, s, a)
						if len(done) != 0 || s.live.Load() != 1 || !a.WA().IsConnected() {
							t.Fatalf("outage %d: ended = %v, %d live connections", i+1, len(done) == 1, s.live.Load())
						}
					}
					dials := s.dials.Load()
					time.Sleep(time.Hour)
					if len(done) != 0 || s.live.Load() != 1 || s.dials.Load() != dials {
						t.Errorf("an hour later: ended = %v, %d live connections, %d new dials", len(done) == 1, s.live.Load(), s.dials.Load()-dials)
					}
				})
			})
		}
	}
}

func TestFirstLoginRefused(t *testing.T) {
	for mode, want := range map[app.SyncMode]int{app.SyncModeFollow: 1, app.SyncModeOnce: 0} {
		t.Run(string(mode), func(t *testing.T) {
			stderr := stderrFile(t)
			s := &outageServer{}
			s.refuse.Store(&waBinary.Node{Tag: "failure", Attrs: waBinary.Attrs{"reason": "429"}})
			opts := supervisedOptions()
			opts.Mode = mode
			// Refused while sync still prepares: it is said when it can try again.
			opts.AfterConnect = func(context.Context) error { time.Sleep(5 * time.Second); return nil }
			followServer(t, s, opts, func(t *testing.T, _ *app.App, _ <-chan error) {
				time.Sleep(20 * time.Second)
				if n := strings.Count(stderr(), "WhatsApp refused the login"); n != want {
					t.Errorf("said %d times before the next attempt, want %d", n, want)
				}
				time.Sleep(10 * time.Minute)
			})
			if n := strings.Count(stderr(), "WhatsApp refused the login (429"); n != want {
				t.Errorf("said %d times, want %d:\n%s", n, want, stderr())
			}
			if n := s.dials.Load(); n != int32(1+3*want) {
				t.Errorf("%d logins in 10 minutes, want %d", n, 1+3*want)
			}
		})
	}
}

func TestRefusedLoginIsSaidAgainWhenItsCodeChanges(t *testing.T) {
	stderr := stderrFile(t)
	s := &outageServer{}
	followServer(t, s, supervisedOptions(), func(t *testing.T, a *app.App, _ <-chan error) {
		refusal := func(code string) *waBinary.Node {
			return &waBinary.Node{Tag: "failure", Attrs: waBinary.Attrs{"reason": code, "message": "for 15551234567"}}
		}
		s.refuse.Store(refusal("400"))
		s.push <- *refusal("400")
		time.Sleep(5 * time.Minute)
		// Commands that log in by themselves don't move sync's own attempts.
		s.refuse.Store(refusal("429"))
		before := s.dials.Load()
		for range 5 {
			_ = a.Connect(t.Context(), false, nil)
			time.Sleep(2 * time.Second) // until the server closes
		}
		s.refuse.Store(refusal("409"))
		time.Sleep(55 * time.Minute)
		if n := s.dials.Load() - before; n != 6 {
			t.Errorf("%d logins, want the 5 commands and one of sync's", n)
		}
	})
	var said []string
	for line := range strings.Lines(stderr()) {
		if strings.HasPrefix(line, "WhatsApp refused") {
			said = append(said, line[len("WhatsApp refused the login "):len(line)-1])
		}
	}
	want := []string{
		"(400: unknown error). Next attempt in about 1m0s, then less often, down to once an hour.",
		"(429: unknown error). Next attempt in about 2m0s, then less often, down to once an hour.",
		"(409: client user agent was rejected). Not retrying until restarted.",
	}
	if !slices.Equal(said, want) || strings.Contains(stderr(), "15551234567") {
		t.Errorf("said %q\nwant %q\n%s", said, want, stderr())
	}
}

func TestLongerBanIsSaidAgain(t *testing.T) {
	stderr := stderrFile(t)
	s := &outageServer{}
	followServer(t, s, supervisedOptions(), func(t *testing.T, _ *app.App, _ <-chan error) {
		ban := func(seconds string) *waBinary.Node {
			return &waBinary.Node{Tag: "failure", Attrs: waBinary.Attrs{"reason": "402", "code": "101", "expire": seconds}}
		}
		s.refuse.Store(ban("90"))
		s.push <- *ban("90")
		time.Sleep(3 * time.Minute)
		s.refuse.Store(ban("86400"))
		time.Sleep(23 * time.Hour)
		if n := s.dials.Load(); n != 3 {
			t.Errorf("%d logins, want the first one and one after each short ban", n)
		}
	})
	var said []string
	for line := range strings.Lines(stderr()) {
		if strings.HasPrefix(line, "WhatsApp refused") {
			said = append(said, line[strings.LastIndex(line, " in ")+1:len(line)-1])
		}
	}
	if want := []string{"in 1m30s.", "in 24h0m0s."}; !slices.Equal(said, want) {
		t.Errorf("said %q, want %q\n%s", said, want, stderr())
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
		for name, opts := range map[string]app.SyncOptions{"defaults": {Mode: app.SyncModeFollow}, "supervised": supervisedOptions()} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				s := &outageServer{}
				followServer(t, s, opts, func(t *testing.T, a *app.App, _ <-chan error) {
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
				})
			})
		}
	}
}
