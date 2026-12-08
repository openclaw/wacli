package onboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"testing"
	"time"

	"github.com/openclaw/wacli/internal/guard"
)

type fakeDriver struct {
	mu    sync.Mutex
	calls []Method
	run   func(m Method, h Hooks) (int64, error)
}

func (f *fakeDriver) Login(_ context.Context, m Method, h Hooks) (int64, error) {
	f.mu.Lock()
	f.calls = append(f.calls, m)
	f.mu.Unlock()
	return f.run(m, h)
}

type recorder struct {
	mu     sync.Mutex
	events []Event
}

func (r *recorder) emit(e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *recorder) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		out = append(out, e.Event)
	}
	return out
}

func (r *recorder) raw() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := json.Marshal(r.events)
	return string(b)
}

type harness struct {
	t    *testing.T
	sess *Session
	rec  *recorder
	mode guard.Mode
}

func start(t *testing.T, d Driver, set ModeSetter, wait time.Duration) *harness {
	t.Helper()
	h := &harness{t: t, rec: &recorder{}, mode: guard.Off}
	if set == nil {
		set = func(_ context.Context, m guard.Mode, _ time.Duration) (guard.State, error) {
			h.mode = m
			return guard.State{Mode: m}, nil
		}
	}
	sess, err := Start(context.Background(), Options{
		Driver:      d,
		SetMode:     set,
		CurrentMode: func() guard.Mode { return h.mode },
		Emit:        h.rec.emit,
		ModeWait:    wait,
		NormalizePhone: func(p string) (string, error) {
			if strings.Contains(p, "x") {
				return "", errors.New("bad")
			}
			return strings.TrimPrefix(strings.ReplaceAll(p, " ", ""), "+"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	h.sess = sess
	return h
}

func (h *harness) origin() string { return strings.Split(h.sess.URL, "/s/")[0] }

func (h *harness) post(route string, body any) (int, map[string]any) {
	h.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, h.sess.URL+route, bytes.NewReader(b))
	req.Header.Set("Origin", h.origin())
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (h *harness) state() State {
	h.t.Helper()
	res, err := http.Get(h.sess.URL + "state")
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var st State
	_ = json.NewDecoder(res.Body).Decode(&st)
	return st
}

func (h *harness) waitStep(step string) State {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := h.state(); st.Step == step {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("step %q never came; state %+v, events %v", step, h.state(), h.rec.names())
	return State{}
}

func (h *harness) done() State {
	h.t.Helper()
	select {
	case st := <-h.sess.Done:
		return st
	case <-time.After(3 * time.Second):
		h.t.Fatalf("not done; events %v", h.rec.names())
	}
	return State{}
}

func TestRequestsOutsideThePageAreRefused(t *testing.T) {
	h := start(t, &fakeDriver{run: func(Method, Hooks) (int64, error) { return 0, nil }}, nil, time.Minute)

	req, _ := http.NewRequest(http.MethodGet, h.sess.URL+"state", nil)
	req.Host = "evil.example:80"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("wrong host: %d", res.StatusCode)
	}

	res, err = http.Get(h.origin() + "/s/guess/state")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong secret: %d", res.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, h.sess.URL+"start", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.example")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST: %d", res.StatusCode)
	}

	res, err = http.Get(h.sess.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("page headers: csp=%q referrer=%q", csp, res.Header.Get("Referrer-Policy"))
	}
}

func TestQRFlowLinksSyncsAndSavesMode(t *testing.T) {
	release := make(chan struct{})
	d := &fakeDriver{run: func(_ Method, hk Hooks) (int64, error) {
		hk.OnQR("2@secret-login-ref,abc")
		hk.OnLinked("79990000000")
		<-release
		return 42, nil
	}}
	h := start(t, d, nil, time.Minute)

	if code, _ := h.post("start", map[string]any{}); code != http.StatusAccepted {
		t.Fatalf("start: %d", code)
	}
	st := h.waitStep(StepMode)
	if !st.Syncing || st.Account != "79990000000" {
		t.Fatalf("mode step while syncing: %+v", st)
	}
	if code, _ := h.post("mode", map[string]any{"mode": "ask", "for": ""}); code != http.StatusAccepted {
		t.Fatalf("mode: %d", code)
	}
	if st := h.state(); st.Step != StepMode || !st.ModeSet {
		t.Fatalf("must wait for the sync after the mode: %+v", st)
	}
	close(release)
	final := h.done()
	if final.Mode != "ask" || final.Messages != 42 {
		t.Fatalf("final: %+v", final)
	}
	got := strings.Join(h.rec.names(), ",")
	want := "url,waiting_method,waiting_scan,linked,waiting_mode,mode,synced,done"
	if got != want {
		t.Fatalf("events %s, want %s", got, want)
	}
	if strings.Contains(h.rec.raw(), "secret-login-ref") {
		t.Fatal("the QR code reached the agent's events")
	}
	select {
	case <-h.sess.Shown:
		t.Fatal("Shown before the page fetched the final state")
	default:
	}
	if st := h.state(); st.Step != StepDone {
		t.Fatalf("final state: %+v", st)
	}
	select {
	case <-h.sess.Shown:
	case <-time.After(time.Second):
		t.Fatal("Shown not closed after the page saw done")
	}
}

func TestPhoneFlowShowsCodeOnlyOnThePage(t *testing.T) {
	d := &fakeDriver{run: func(m Method, hk Hooks) (int64, error) {
		hk.OnPairCode("ABCD-EFGH")
		time.Sleep(50 * time.Millisecond)
		return 0, errors.New("pairing timed out")
	}}
	h := start(t, d, nil, time.Minute)

	if code, out := h.post("start", map[string]any{"phone": "+7 x"}); code != http.StatusBadRequest || out["error"] != "bad_phone" {
		t.Fatalf("bad phone: %d %v", code, out)
	}
	if code, _ := h.post("start", map[string]any{"phone": "+7 999 000 00 00"}); code != http.StatusAccepted {
		t.Fatalf("start phone: %d", code)
	}
	if st := h.waitStep(StepCode); st.PairCode != "ABCD-EFGH" {
		t.Fatalf("code step: %+v", st)
	}
	h.waitStep(StepError)
	if strings.Contains(h.rec.raw(), "ABCD-EFGH") {
		t.Fatal("the pairing code reached the agent's events")
	}
	if d.calls[0].Phone != "79990000000" {
		t.Fatalf("phone passed to driver: %q", d.calls[0].Phone)
	}
	if code, _ := h.post("retry", map[string]any{}); code != http.StatusAccepted {
		t.Fatalf("retry: %d", code)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		d.mu.Lock()
		n := len(d.calls)
		d.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retry did not call the driver again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFailedSaveKeepsTheModeStepOpen(t *testing.T) {
	d := &fakeDriver{run: func(_ Method, hk Hooks) (int64, error) {
		hk.OnLinked("1")
		return 1, nil
	}}
	refuse := func(context.Context, guard.Mode, time.Duration) (guard.State, error) {
		return guard.State{}, errors.New("store unavailable")
	}
	h := start(t, d, refuse, time.Minute)
	h.post("start", map[string]any{})
	h.waitStep(StepMode)
	code, out := h.post("mode", map[string]any{"mode": "on", "for": "1h"})
	if code != http.StatusConflict || out["error"] != "store_failed" {
		t.Fatalf("refused on: %d %v", code, out)
	}
	if st := h.state(); st.Step != StepMode || st.ModeSet {
		t.Fatalf("after refusal: %+v", st)
	}
	if code, _ := h.post("mode", map[string]any{"mode": "sudo", "for": ""}); code != http.StatusBadRequest {
		t.Fatalf("bad mode: %d", code)
	}
}

func TestNoChoiceKeepsCurrentModeAfterWait(t *testing.T) {
	d := &fakeDriver{run: func(_ Method, hk Hooks) (int64, error) {
		hk.OnLinked("1")
		return 3, nil
	}}
	h := start(t, d, nil, 50*time.Millisecond)
	h.post("start", map[string]any{})
	if final := h.done(); final.Mode != "off" {
		t.Fatalf("mode after no choice: %+v", final)
	}
}

func TestQRSVGIsSelfContained(t *testing.T) {
	svg, err := qrSVG("2@abc,def")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(svg, "<svg") || strings.Contains(svg, "href") || strings.Contains(svg, "<script") {
		t.Fatalf("svg: %.80s", svg)
	}
}

func TestAlreadyLinkedStartsAtMode(t *testing.T) {
	sess, err := Start(context.Background(), Options{LinkedAccount: "123", SetMode: func(ctx context.Context, m guard.Mode, d time.Duration) (guard.State, error) {
		return guard.State{Mode: m}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	h := &harness{t: t, sess: sess, rec: &recorder{}}
	if st := h.state(); !st.AlreadyLinked || st.Step != StepMode || st.Account != "123" {
		t.Fatal(st)
	}
	if code, _ := h.post("start", map[string]any{}); code != http.StatusConflict {
		t.Fatal(code)
	}
	if code, _ := h.post("mode", map[string]any{"mode": "ask", "for": "1h"}); code != http.StatusAccepted {
		t.Fatal(code)
	}
	if st := h.done(); st.Mode != "ask" {
		t.Fatal(st)
	}
}

func TestHistoryChoiceReachesTheDriverAndRetry(t *testing.T) {
	d := &fakeDriver{run: func(Method, Hooks) (int64, error) {
		time.Sleep(20 * time.Millisecond)
		return 0, errors.New("pairing timed out")
	}}
	h := start(t, d, nil, time.Minute)
	if st := h.state(); st.History != HistoryRecent {
		t.Fatalf("default history on the page: %+v", st)
	}
	if code, out := h.post("start", map[string]any{"history": "forever"}); code != http.StatusBadRequest || out["error"] != "bad_history" {
		t.Fatalf("bad history: %d %v", code, out)
	}
	if code, _ := h.post("start", map[string]any{"history": History3Years}); code != http.StatusAccepted {
		t.Fatalf("start: %d", code)
	}
	if st := h.waitStep(StepError); st.History != History3Years {
		t.Fatalf("error state lost the choice: %+v", st)
	}
	if code, _ := h.post("retry", map[string]any{}); code != http.StatusAccepted {
		t.Fatalf("retry: %d", code)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		d.mu.Lock()
		calls := append([]Method(nil), d.calls...)
		d.mu.Unlock()
		if len(calls) == 2 {
			for i, m := range calls {
				if m.History != History3Years {
					t.Fatalf("call %d history %q", i, m.History)
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retry did not call the driver again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPreselectedHistoryIsUsedWhenThePageSendsNone(t *testing.T) {
	d := &fakeDriver{run: func(_ Method, hk Hooks) (int64, error) {
		hk.OnLinked("1")
		return 5, nil
	}}
	rec := &recorder{}
	sess, err := Start(context.Background(), Options{Driver: d, History: History1Year, Emit: rec.emit, ModeWait: 20 * time.Millisecond,
		SetMode: func(context.Context, guard.Mode, time.Duration) (guard.State, error) { return guard.State{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	h := &harness{t: t, sess: sess, rec: rec}
	if st := h.state(); st.History != History1Year {
		t.Fatalf("preselected history on the page: %+v", st)
	}
	h.post("start", map[string]any{})
	h.done()
	if d.calls[0].History != History1Year {
		t.Fatalf("driver got %q", d.calls[0].History)
	}
	if !strings.Contains(rec.raw(), `"event":"linked","account":"1","history":"1y"`) {
		t.Fatalf("linked event without the choice: %s", rec.raw())
	}
}

func TestUnknownPreselectedHistoryIsRefused(t *testing.T) {
	if _, err := Start(context.Background(), Options{History: "forever"}); err == nil {
		t.Fatal("Start accepted an unknown history choice")
	}
}
