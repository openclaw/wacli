// Package onboard serves the one-shot local page of `wacli onboard`: the user
// links WhatsApp (QR code or a pairing code for their number) and picks the
// write mode in their browser, so the agent that started the command never sees
// the QR code or the pairing code.
//
// Any site open in the same browser can send requests to 127.0.0.1, so the
// server answers only under a random secret path, checks Host (DNS rebinding)
// and Origin (cross-site POSTs), and shuts down when done.
package onboard

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"

	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/guard"
)

// Steps of the page.
const (
	StepMethod     = "method"
	StepConnecting = "connecting"
	StepScan       = "scan"
	StepCode       = "code"
	StepMode       = "mode"
	StepDone       = "done"
	StepError      = "error"
)

// Event is one progress line for the agent. It never carries the QR or the
// pairing code: those are for the person only.
type Event struct {
	Event    string `json:"event"`
	URL      string `json:"url,omitempty"`
	Account  string `json:"account,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Until    string `json:"until,omitempty"`
	History  string `json:"history,omitempty"`
	Messages *int64 `json:"messages,omitempty"`
	Message  string `json:"message,omitempty"`
}

// How much history the phone is asked for while linking. The phone decides
// what it actually sends; the choice travels in the pairing handshake, so it
// can only be made before the device is linked.
const (
	HistoryRecent = "recent" // the phone's recent window, about three months
	History1Year  = "1y"
	History3Years = "3y"
	HistoryAll    = "all" // a full sync with no day bound: whatever the phone sends
)

// ValidHistory reports whether h is one of the history choices.
func ValidHistory(h string) bool {
	switch h {
	case HistoryRecent, History1Year, History3Years, HistoryAll:
		return true
	}
	return false
}

// Method is how the person links the device.
type Method struct {
	Phone   string // digits only; empty means QR
	History string // one of the History* choices
}

// Hooks report login progress from the driver.
type Hooks struct {
	OnQR       func(code string)
	OnPairCode func(code string)
	OnLinked   func(account string)
}

// Driver links the device and bootstraps the local mirror. Login blocks until
// the first sync is idle (or fails). It is called again on retry.
type Driver interface {
	Login(ctx context.Context, m Method, h Hooks) (messages int64, err error)
}

// ModeSetter saves the selection submitted by the setup page.
type ModeSetter func(ctx context.Context, m guard.Mode, d time.Duration) (guard.State, error)

// Options configure a session.
type Options struct {
	Profile        string
	LinkedAccount  string
	History        string // preselected history choice; default HistoryRecent
	Driver         Driver
	SetMode        ModeSetter
	CurrentMode    func() guard.Mode
	Emit           func(Event)
	Addr           string        // listen address; default 127.0.0.1:0
	ModeWait       time.Duration // how long the mode step waits; default 10m
	NormalizePhone func(string) (string, error)
}

// State is what the page polls.
type State struct {
	AlreadyLinked bool   `json:"alreadyLinked,omitempty"`
	Step          string `json:"step"`
	QRSVG         string `json:"qrSvg,omitempty"`
	PairCode      string `json:"pairCode,omitempty"`
	Phone         string `json:"phone,omitempty"`
	Account       string `json:"account,omitempty"`
	History       string `json:"history,omitempty"`
	Syncing       bool   `json:"syncing"`
	Messages      int64  `json:"messages"`
	SyncErr       string `json:"syncError,omitempty"`
	Mode          string `json:"mode,omitempty"`
	ModeSet       bool   `json:"modeSet"`
	Error         string `json:"error,omitempty"`
}

// Session is a running page.
type Session struct {
	URL  string
	Done <-chan State
	// Shown is closed once the page has fetched the final state, so the
	// command can keep serving until the person sees "Done".
	Shown <-chan struct{}

	srv    *http.Server
	cancel context.CancelFunc
}

// Close stops the page and any login in progress.
func (s *Session) Close() {
	s.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
}

var modeSpans = map[string]time.Duration{"": 0, "1h": time.Hour, "1d": 24 * time.Hour, "1w": 7 * 24 * time.Hour}

const maxBody = 4096

type server struct {
	opts   Options
	ctx    context.Context
	origin string
	base   string

	mu        sync.Mutex
	state     State
	method    *Method
	running   bool
	applying  bool
	finished  bool
	modeTimer *time.Timer
	done      chan State
	shown     chan struct{}
	shownOnce sync.Once
}

// Start listens on 127.0.0.1 and returns the page URL.
func Start(parent context.Context, opts Options) (*Session, error) {
	if opts.ModeWait <= 0 {
		opts.ModeWait = 10 * time.Minute
	}
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:0"
	}
	if opts.History == "" {
		opts.History = HistoryRecent
	}
	if !ValidHistory(opts.History) {
		return nil, fmt.Errorf("unknown history choice %q", opts.History)
	}
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", opts.Addr)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &server{
		opts:   opts,
		ctx:    ctx,
		origin: "http://" + ln.Addr().String(),
		base:   "/s/" + base64.RawURLEncoding.EncodeToString(secretBytes) + "/",
		state:  State{Step: StepMethod, History: opts.History},
		done:   make(chan State, 1),
		shown:  make(chan struct{}),
	}
	if opts.CurrentMode != nil {
		s.state.Mode = string(opts.CurrentMode())
	}
	if opts.LinkedAccount != "" {
		s.state.Step = StepMode
		s.state.Account = opts.LinkedAccount
		s.state.AlreadyLinked = true
		s.emit(Event{Event: "already_logged_in", Account: opts.LinkedAccount})
		s.mu.Lock()
		s.armModeTimer()
		s.mu.Unlock()
	}
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	sess := &Session{URL: s.origin + s.base, Done: s.done, Shown: s.shown, srv: srv, cancel: cancel}
	s.emit(Event{Event: "url", URL: sess.URL})
	if opts.LinkedAccount != "" {
		s.emit(Event{Event: "waiting_mode"})
	} else {
		s.emit(Event{Event: "waiting_method"})
	}
	return sess, nil
}

func (s *server) emit(e Event) {
	if s.opts.Emit != nil {
		s.opts.Emit(e)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func errBody(code string) map[string]string { return map[string]string{"error": code} }

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != strings.TrimPrefix(s.origin, "http://") {
		writeJSON(w, http.StatusMisdirectedRequest, errBody("wrong_host"))
		return
	}
	if !strings.HasPrefix(r.URL.Path, s.base) {
		writeJSON(w, http.StatusNotFound, errBody("not_found"))
		return
	}
	route := strings.TrimPrefix(r.URL.Path, s.base)
	if r.Method == http.MethodGet {
		switch route {
		case "":
			html, csp := page(guard.SupportsBrowserModes(), s.opts.Profile)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Security-Policy", csp)
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = io.WriteString(w, html)
		case "state":
			s.mu.Lock()
			st := s.state
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, st)
			if st.Step == StepDone {
				s.shownOnce.Do(func() { close(s.shown) })
			}
		default:
			writeJSON(w, http.StatusNotFound, errBody("not_found"))
		}
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusNotFound, errBody("not_found"))
		return
	}
	if r.Header.Get("Origin") != s.origin {
		writeJSON(w, http.StatusForbidden, errBody("wrong_origin"))
		return
	}
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("bad_request"))
		return
	}
	switch route {
	case "start":
		s.handleStart(w, body)
	case "retry":
		s.handleRetry(w)
	case "mode":
		s.handleMode(w, body)
	default:
		writeJSON(w, http.StatusNotFound, errBody("not_found"))
	}
}

func (s *server) handleStart(w http.ResponseWriter, body map[string]any) {
	s.mu.Lock()
	if s.state.Step != StepMethod || s.method != nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, errBody("already_started"))
		return
	}
	m := Method{History: s.opts.History}
	if h, _ := body["history"].(string); h != "" {
		if !ValidHistory(h) {
			s.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, errBody("bad_history"))
			return
		}
		m.History = h
	}
	if phone, _ := body["phone"].(string); strings.TrimSpace(phone) != "" {
		if s.opts.NormalizePhone == nil {
			s.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, errBody("bad_phone"))
			return
		}
		normalized, err := s.opts.NormalizePhone(phone)
		if err != nil || normalized == "" {
			s.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, errBody("bad_phone"))
			return
		}
		m.Phone = normalized
	}
	s.method = &m
	s.mu.Unlock()
	go s.runLogin()
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *server) handleRetry(w http.ResponseWriter) {
	s.mu.Lock()
	ok := s.method != nil && !s.running && s.state.Step == StepError
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusConflict, errBody("nothing_to_retry"))
		return
	}
	go s.runLogin()
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *server) handleMode(w http.ResponseWriter, body map[string]any) {
	modeText, _ := body["mode"].(string)
	span, _ := body["for"].(string)
	d, okSpan := modeSpans[span]
	m, err := guard.ParseMode(modeText)
	if err != nil || !okSpan || (modeText != "off" && modeText != "ask" && modeText != "on") {
		writeJSON(w, http.StatusBadRequest, errBody("bad_mode"))
		return
	}
	s.mu.Lock()
	if s.state.Step != StepMode || s.state.ModeSet || s.applying || s.opts.SetMode == nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, errBody("not_waiting_for_mode"))
		return
	}
	s.applying = true
	if s.modeTimer != nil {
		s.modeTimer.Stop()
	}
	s.mu.Unlock()

	if m == guard.Off {
		d = 0
	}
	st, setErr := s.opts.SetMode(s.ctx, m, d)

	s.mu.Lock()
	s.applying = false
	if setErr != nil {
		code := "store_failed"
		s.state.Error = code
		s.armModeTimer()
		s.mu.Unlock()
		s.emit(Event{Event: "mode_error", Mode: modeText, Message: code})
		writeJSON(w, http.StatusConflict, map[string]string{"error": code, "pick": modeText})
		return
	}
	s.state.Mode = string(st.Mode)
	s.state.ModeSet = true
	s.state.Error = ""
	ev := Event{Event: "mode", Mode: string(st.Mode)}
	if !st.Until.IsZero() {
		ev.Until = st.Until.UTC().Format(time.RFC3339)
	}
	s.mu.Unlock()
	s.emit(ev)
	s.maybeFinish()
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

// armModeTimer keeps the current mode if the person does not choose in time.
// Callers hold s.mu.
func (s *server) armModeTimer() {
	if s.modeTimer != nil {
		s.modeTimer.Stop()
	}
	s.modeTimer = time.AfterFunc(s.opts.ModeWait, func() {
		s.mu.Lock()
		if !s.state.ModeSet && !s.applying {
			s.state.ModeSet = true
		}
		s.mu.Unlock()
		s.maybeFinish()
	})
}

func (s *server) set(f func(st *State)) {
	s.mu.Lock()
	f(&s.state)
	s.mu.Unlock()
}

func (s *server) runLogin() {
	s.mu.Lock()
	if s.running || s.method == nil {
		s.mu.Unlock()
		return
	}
	s.running = true
	m := *s.method
	s.state = State{Step: StepConnecting, Phone: m.Phone, History: m.History, Mode: s.state.Mode}
	s.mu.Unlock()

	var linked atomic.Bool
	hooks := Hooks{
		OnQR: func(code string) {
			svg, err := qrSVG(code)
			if err != nil {
				return
			}
			first := false
			s.set(func(st *State) {
				first = st.Step != StepScan
				st.Step, st.QRSVG = StepScan, svg
			})
			if first {
				s.emit(Event{Event: "waiting_scan"})
			}
		},
		OnPairCode: func(code string) {
			s.set(func(st *State) { st.Step, st.PairCode = StepCode, code })
			s.emit(Event{Event: "waiting_code"})
		},
		OnLinked: func(account string) {
			linked.Store(true)
			s.mu.Lock()
			s.state.Step, s.state.QRSVG, s.state.PairCode = StepMode, "", ""
			s.state.Account, s.state.Syncing = account, true
			s.armModeTimer()
			s.mu.Unlock()
			s.emit(Event{Event: "linked", Account: account, History: m.History})
			s.emit(Event{Event: "waiting_mode"})
		},
	}
	messages, err := s.opts.Driver.Login(s.ctx, m, hooks)

	s.mu.Lock()
	s.running = false
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if !linked.Load() {
		msg := "the login did not finish"
		if err != nil {
			msg = err.Error()
		}
		s.state = State{Step: StepError, Error: msg, Phone: m.Phone, History: m.History, Mode: s.state.Mode}
		s.mu.Unlock()
		s.emit(Event{Event: "error", Message: msg})
		return
	}
	s.state.Syncing = false
	s.state.Messages = messages
	if err != nil {
		s.state.SyncErr = err.Error()
	}
	s.mu.Unlock()
	n := messages
	s.emit(Event{Event: "synced", Messages: &n, Message: errText(err)})
	s.maybeFinish()
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *server) maybeFinish() {
	s.mu.Lock()
	if s.finished || s.state.Step != StepMode || s.state.Syncing || !s.state.ModeSet || s.applying {
		s.mu.Unlock()
		return
	}
	s.finished = true
	if s.modeTimer != nil {
		s.modeTimer.Stop()
	}
	if s.opts.CurrentMode != nil {
		s.state.Mode = string(s.opts.CurrentMode())
	}
	s.state.Step = StepDone
	st := s.state
	s.mu.Unlock()
	n := st.Messages
	s.emit(Event{Event: "done", Account: st.Account, Mode: st.Mode, Messages: &n})
	s.done <- st
}

// String renders an event as a line for a person reading the terminal.
func (e Event) String() string {
	switch e.Event {
	case "url":
		return "Open this page to link WhatsApp: " + e.URL
	case "waiting_method":
		return "Waiting for you on the page…"
	case "waiting_scan":
		return "Scan the QR code on the page with WhatsApp (Settings → Linked devices)."
	case "waiting_code":
		return "Enter the pairing code shown on the page in WhatsApp on your phone."
	case "already_logged_in":
		return "WhatsApp is already linked. Choose the write mode on the page."
	case "linked":
		switch e.History {
		case History1Year:
			return "Linked as +" + e.Account + ". Loading up to a year of history; this can take a while…"
		case History3Years:
			return "Linked as +" + e.Account + ". Loading up to three years of history; this can take a while…"
		case HistoryAll:
			return "Linked as +" + e.Account + ". Loading all the history the phone sends; this can take a while…"
		}
		return "Linked as +" + e.Account + ". Loading recent history…"
	case "history_ignored":
		return "WhatsApp is already linked, so the history choice does nothing now: " + e.Message
	case "waiting_mode":
		return "Choose the write mode on the page."
	case "mode":
		return "Write mode: " + e.Mode
	case "mode_error":
		return "Could not save write mode " + e.Mode + ": " + e.Message
	case "synced":
		if e.Message != "" {
			return "History sync stopped: " + e.Message
		}
		return fmt.Sprintf("History loaded: %d messages.", derefInt(e.Messages))
	case "done":
		return fmt.Sprintf("Done: +%s, write mode %s, %d messages.", e.Account, e.Mode, derefInt(e.Messages))
	case "error":
		return "Login failed (the page offers a retry): " + e.Message
	}
	return e.Event
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
