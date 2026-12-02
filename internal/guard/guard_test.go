package guard

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func withMode(t *testing.T, m Mode) {
	t.Helper()
	prev := ModeHook
	ModeHook = func() State { return State{Mode: m, Protected: true} }
	t.Cleanup(func() { ModeHook = prev })
}

func withAnswer(t *testing.T, a Answer) *[]Prompt {
	t.Helper()
	var seen []Prompt
	prev := ConfirmHook
	ConfirmHook = func(_ context.Context, p Prompt) (Answer, error) {
		seen = append(seen, p)
		return a, nil
	}
	t.Cleanup(func() { ConfirmHook = prev })
	return &seen
}

func code(err error) int {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Code
	}
	if err == nil {
		return 0
	}
	return 1
}

func sendText(to, msg string) Action {
	return Action{Path: "send text", Flags: []Flag{{"to", to}, {"message", msg}, {"json", "true"}}}
}

func TestCheckByModeAndClass(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		mode   Mode
		answer Answer
		action Action
		want   int
		asked  int
	}{
		{"read in off", Off, Denied, Action{Path: "messages list"}, 0, 0},
		{"local in off", Off, Denied, Action{Path: "sync"}, 0, 0},
		{"send in off", Off, Approved, sendText("+79990000000", "hi"), ExitWritesOff, 0},
		{"unknown command is outbound", Off, Approved, Action{Path: "send hologram"}, ExitWritesOff, 0},
		{"send in on", On, Denied, sendText("+79990000000", "hi"), 0, 0},
		{"send in ask approved", Ask, Approved, sendText("79990000000@s.whatsapp.net", "hi"), 0, 1},
		{"send in ask denied", Ask, Denied, sendText("+79990000000", "hi"), ExitDenied, 1},
		{"send in ask without a human", Ask, NoChannel, sendText("+79990000000", "hi"), ExitDenied, 1},
		{"name recipient in ask", Ask, Approved, sendText("Mom", "hi"), 2, 0},
		{"name recipient in on", On, Approved, sendText("Nor", "hi"), 2, 0},
		{"webhook sync in off", Off, Approved, Action{Path: "sync", Flags: []Flag{{"webhook", "https://x.example/h"}}}, ExitWritesOff, 0},
		{"webhook sync in ask", Ask, Denied, Action{Path: "sync", Flags: []Flag{{"follow", "true"}, {"webhook", "https://x.example/h"}}}, ExitDenied, 1},
		{"plain sync in off", Off, Approved, Action{Path: "sync", Flags: []Flag{{"once", "true"}}}, 0, 0},
		{"pick in ask", Ask, Approved, Action{Path: "send text", Flags: []Flag{{"to", "+79990000000"}, {"pick", "1"}}}, 2, 0},
		{"too long to review", Ask, Approved, sendText("+79990000000", strings.Repeat("я", maxValueRunes+1)), 2, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withMode(t, tc.mode)
			seen := withAnswer(t, tc.answer)
			err := Check(ctx, tc.action, Options{})
			if got := code(err); got != tc.want {
				t.Fatalf("exit code = %d (%v), want %d", got, err, tc.want)
			}
			if len(*seen) != tc.asked {
				t.Fatalf("asked %d times, want %d", len(*seen), tc.asked)
			}
		})
	}
}

func TestHardReadOnlyRefusesOutboundInAnyMode(t *testing.T) {
	withMode(t, On)
	seen := withAnswer(t, Approved)
	if err := Check(context.Background(), sendText("+79990000000", "hi"), Options{HardReadOnly: true}); code(err) != ExitWritesOff {
		t.Fatalf("--read-only send in mode on = %v", err)
	}
	if err := Check(context.Background(), Action{Path: "messages list"}, Options{HardReadOnly: true}); err != nil {
		t.Fatalf("--read-only read = %v", err)
	}
	if len(*seen) != 0 {
		t.Fatal("--read-only must refuse without asking")
	}
}

func TestPromptShowsRecipientNameAndFullText(t *testing.T) {
	withMode(t, Ask)
	seen := withAnswer(t, Approved)
	a := sendText("+79990000000", "строка 1\nстрока 2")
	a.RecipientName = func(string) string { return "Мама" }
	if err := Check(context.Background(), a, Options{}); err != nil {
		t.Fatal(err)
	}
	p := (*seen)[0]
	for _, want := range []string{"Кому: Мама (+79990000000)", "Текст:\nстрока 1\nстрока 2"} {
		if !strings.Contains(p.Body, want) {
			t.Fatalf("prompt body %q lacks %q", p.Body, want)
		}
	}
	if strings.Contains(p.Body, "json") {
		t.Fatalf("output-only flag shown: %q", p.Body)
	}
	if p.Accept != "Отправить" {
		t.Fatalf("accept = %q", p.Accept)
	}
}

func TestEnsureWriteClassFailsClosedForReads(t *testing.T) {
	withMode(t, On)
	_ = Check(context.Background(), Action{Path: "messages list"}, Options{})
	if err := EnsureWriteClass(); code(err) != ExitWritesOff {
		t.Fatalf("EnsureWriteClass after a read = %v", err)
	}
	_ = Check(context.Background(), Action{Path: "sync"}, Options{})
	if err := EnsureWriteClass(); err != nil {
		t.Fatalf("EnsureWriteClass after a local command = %v", err)
	}
}

func TestDecodeStateExpiry(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	if m, _ := decodeState("on|1800000100", base); m != On {
		t.Fatalf("before expiry: %v", m)
	}
	if m, _ := decodeState("on|1800000000", base); m != Off {
		t.Fatalf("at expiry: %v", m)
	}
	for _, raw := range []string{"", "garbage", "on|x"} {
		if m, _ := decodeState(raw, base); m != Off {
			t.Fatalf("decodeState(%q) = %v, want off", raw, m)
		}
	}
}

func TestSetModeOnNeedsHumanAndFileStoreRoundTrip(t *testing.T) {
	prev := storeOverride
	storeOverride = fileStore{path: filepath.Join(t.TempDir(), "mode")}
	t.Cleanup(func() { storeOverride = prev })

	withAnswer(t, Denied)
	if _, err := SetMode(context.Background(), On, 0); code(err) != ExitDenied {
		t.Fatalf("SetMode(on) denied = %v", err)
	}
	if st, _ := Load(); st.Mode != Off {
		t.Fatalf("mode after denied on = %v", st.Mode)
	}
	if _, err := SetMode(context.Background(), Ask, 0); code(err) != ExitDenied {
		t.Fatalf("SetMode(ask) denied = %v", err)
	}
	withAnswer(t, Approved)
	if _, err := SetMode(context.Background(), Ask, 0); err != nil {
		t.Fatal(err)
	}
	if st, _ := Load(); st.Mode != Ask || st.Protected {
		t.Fatalf("after ask: %+v", st)
	}
	st, err := SetMode(context.Background(), On, 2*time.Hour)
	if err != nil || st.Mode != On || st.Until.IsZero() {
		t.Fatalf("SetMode(on, 2h) = %+v, %v", st, err)
	}
	if _, err := SetMode(context.Background(), Off, 0); err != nil {
		t.Fatal(err)
	}
	if st, _ := Load(); st.Mode != Off {
		t.Fatalf("after off: %v", st.Mode)
	}
}

func TestIsAddress(t *testing.T) {
	for v, want := range map[string]bool{
		"+7 (999) 000-00-00":         true,
		"79990000000@s.whatsapp.net": true,
		"120363000000000000@g.us":    true,
		"Mom":                        false,
		"12345":                      false,
		"Team @ work":                false,
	} {
		if got := isAddress(v); got != want {
			t.Errorf("isAddress(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestStateJSONOmitsMissingEnd(t *testing.T) {
	b, _ := json.Marshal(State{Mode: On, Protected: true})
	if string(b) != `{"mode":"on","protected":true}` {
		t.Fatalf("no end: %s", b)
	}
	b, _ = json.Marshal(State{Mode: On, Until: time.Unix(1_800_000_000, 0)})
	if !strings.Contains(string(b), `"until":"2027-01-15T08:00:00Z"`) {
		t.Fatalf("with end: %s", b)
	}
}

func TestWriteAccessChangeRefusedUnderReadOnly(t *testing.T) {
	if err := Check(context.Background(), Action{Path: "write-access", Args: []string{"ask"}}, Options{HardReadOnly: true}); code(err) != ExitWritesOff {
		t.Fatalf("write-access ask under --read-only = %v", err)
	}
	if err := Check(context.Background(), Action{Path: "write-access"}, Options{HardReadOnly: true}); err != nil {
		t.Fatalf("showing the mode under --read-only = %v", err)
	}
}

func TestSetModeDistinguishesUnavailableConfirmation(t *testing.T) {
	withAnswer(t, NoChannel)
	for _, m := range []Mode{Ask, On} {
		_, err := SetMode(context.Background(), m, 0)
		var denied *Error
		if !errors.As(err, &denied) || denied.Reason != "no_human_channel" || denied.Code != ExitDenied {
			t.Fatalf("%s: %v", m, err)
		}
	}
}

func TestSavedOffTakesPrecedenceOverLegacyGrant(t *testing.T) {
	st := fileStore{path: filepath.Join(t.TempDir(), "write-mode"), legacy: func() (string, error) { return "on", nil }}
	if got, err := st.get(); err != nil || got != "on" {
		t.Fatal(got, err)
	}
	if err := st.set("off"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.get(); err != nil || got != "off" {
		t.Fatal(got, err)
	}
}

func TestBrowserModePersistsWithoutDialog(t *testing.T) {
	prev := storeOverride
	storeOverride = fileStore{path: filepath.Join(t.TempDir(), "write-mode")}
	t.Cleanup(func() { storeOverride = prev })
	withAnswer(t, NoChannel)
	for _, m := range []Mode{Ask, On, Off} {
		saved, err := SaveBrowserMode(context.Background(), m, time.Hour)
		if runtime.GOOS != "darwin" && m != Off {
			if err == nil {
				t.Fatalf("enabled %s on %s", m, runtime.GOOS)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := Load()
		if err != nil || loaded.Mode != m || !loaded.Until.Equal(saved.Until) || loaded.Until.IsZero() != (m == Off) {
			t.Fatalf("saved %v, loaded %v, error %v", saved, loaded, err)
		}
	}
}
