package resolve

import (
	"fmt"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/store"
)

type fakeSource struct {
	contacts []store.Contact
	groups   []store.Group
	chats    []store.Chat
}

func (f *fakeSource) SearchContacts(query string, limit int) ([]store.Contact, error) {
	q := strings.ToLower(query)
	var out []store.Contact
	for _, c := range f.contacts {
		if contains(c.Name, q) || contains(c.Alias, q) || contains(c.Phone, q) || contains(c.JID, q) {
			out = append(out, c)
		}
	}
	return capN(out, limit), nil
}

func (f *fakeSource) ListGroups(query string, limit int) ([]store.Group, error) {
	q := strings.ToLower(query)
	var out []store.Group
	for _, g := range f.groups {
		if contains(g.Name, q) || contains(g.JID, q) {
			out = append(out, g)
		}
	}
	return capN(out, limit), nil
}

func (f *fakeSource) ListChats(query string, limit int) ([]store.Chat, error) {
	q := strings.ToLower(query)
	var out []store.Chat
	for _, c := range f.chats {
		if contains(c.Name, q) || contains(c.JID, q) {
			out = append(out, c)
		}
	}
	return capN(out, limit), nil
}

func contains(h, needle string) bool {
	return needle == "" || strings.Contains(strings.ToLower(h), needle)
}

func capN[T any](xs []T, n int) []T {
	if n > 0 && len(xs) > n {
		return xs[:n]
	}
	return xs
}

func TestLooksLikePhone(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"491701234567", true},
		{"+49 170 1234567", true},
		{"(415) 555-1212", true},
		{"123.456.7890", true},
		{"1234567890@s.whatsapp.net", false},
		{"john", false},
		{"jose-maria", false},
		{"12a34", false},
		{"++1234567890", false},
	} {
		if got := LooksLikePhone(tc.in); got != tc.want {
			t.Errorf("LooksLikePhone(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	if got := NormalizePhone("+49 (170) 123-45.67"); got != "491701234567" {
		t.Fatalf("NormalizePhone = %q", got)
	}
}

func TestResolveRanksExactAndAliases(t *testing.T) {
	src := &fakeSource{
		contacts: []store.Contact{
			{JID: "1@s.whatsapp.net", Name: "Johnny Appleseed"},
			{JID: "2@s.whatsapp.net", Name: "John"},
			{JID: "3@s.whatsapp.net", Name: "Someone Else", Alias: "mom"},
		},
	}
	got, err := Resolve(src, "John", 10)
	if err != nil {
		t.Fatalf("Resolve John: %v", err)
	}
	if len(got) == 0 || got[0].JID != "2@s.whatsapp.net" {
		t.Fatalf("expected exact John first, got %+v", got)
	}

	got, err = Resolve(src, "mom", 10)
	if err != nil {
		t.Fatalf("Resolve mom: %v", err)
	}
	if len(got) != 1 || got[0].JID != "3@s.whatsapp.net" || got[0].Name != "mom" {
		t.Fatalf("expected alias mom, got %+v", got)
	}
}

func TestResolveMatchesGroupsAndChats(t *testing.T) {
	src := &fakeSource{
		groups: []store.Group{{JID: "100@g.us", Name: "Family"}},
		chats: []store.Chat{
			{JID: "100@g.us", Name: "Family", Kind: "group"},
			{JID: "200@s.whatsapp.net", Name: "Family Lawyer", Kind: "dm"},
		},
	}
	got, err := Resolve(src, "family", 10)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(got) != 2 || got[0].JID != "100@g.us" || got[0].Kind != KindGroup {
		t.Fatalf("expected group and lawyer chat, got %+v", got)
	}
}

func TestResolveDropsJIDOnlyMatches(t *testing.T) {
	src := &fakeSource{
		groups: []store.Group{
			{JID: "123@g.us", Name: "Family"},
			{JID: "456@g.us", Name: "Poker Night"},
		},
		chats: []store.Chat{
			{JID: "789@g.us", Name: "Work", Kind: "group"},
		},
	}
	got, err := Resolve(src, "us", 10)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no JID-only hits, got %+v", got)
	}
}

func TestResolveKeepsHiddenFieldHits(t *testing.T) {
	src := &forcingSource{forced: []store.Contact{
		{JID: "push@s.whatsapp.net", Name: "Visible Name"},
	}}
	got, err := Resolve(src, "hidden", 10)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(got) != 1 || got[0].Score == 0 {
		t.Fatalf("expected hidden-field hit to survive, got %+v", got)
	}
}

func TestResolveSortsAfterReplacementBeforeLimit(t *testing.T) {
	src := &fakeSource{
		contacts: []store.Contact{
			{JID: "b", Name: "Team ς"},
			{JID: "a", Name: "team Σ"},
			{JID: "c", Name: "Team Alpha"},
			{JID: "d", Name: "Team Zulu"},
		},
		groups: []store.Group{{JID: "d", Name: "Team"}},
		chats:  []store.Chat{{JID: "e", Name: "Team Aardvark"}},
	}
	got, err := Resolve(src, " tEaM ", 3)
	if err != nil {
		t.Fatal(err)
	}
	// Final sigma and capital sigma fold together but have different lowercase
	// forms. Their JIDs decide which one occupies the last available slot.
	want := []string{"d", "c", "a"}
	if len(got) != len(want) {
		t.Fatalf("got %d candidates, want %d", len(got), len(want))
	}
	for i, jid := range want {
		if got[i].JID != jid {
			t.Fatalf("candidate %d = %+v, want JID %q", i, got[i], jid)
		}
	}
	if got[0].Kind != KindGroup || got[0].Score != ScoreExact {
		t.Fatalf("expected the higher-scoring group, got %+v", got[0])
	}
}

func TestResolveKeepsOnlyRealMatchesFromJIDSearch(t *testing.T) {
	src := &fakeSource{contacts: []store.Contact{
		{JID: "team-1", Name: "Uno"},
		{JID: "team-2", Name: "Team Two"},
		{JID: "team-3", Name: "Tres"},
	}}
	got, err := Resolve(src, "team", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].JID != "team-2" {
		t.Fatalf("unexpected candidates: %+v", got)
	}
}

func BenchmarkResolve(b *testing.B) {
	for _, n := range []int{1, 10, 1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			src := &forcingSource{forced: make([]store.Contact, n)}
			for i := range src.forced {
				src.forced[i] = store.Contact{
					JID:  fmt.Sprintf("id-%d", i),
					Name: fmt.Sprintf("Team %05d", i*7919%n),
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				got, err := Resolve(src, "Team", 10)
				if err != nil || len(got) != min(n, 10) {
					b.Fatalf("got %d candidates, err %v", len(got), err)
				}
			}
		})
	}
}

func BenchmarkResolveSparse(b *testing.B) {
	src := &forcingSource{forced: make([]store.Contact, 3000)}
	for i := range src.forced {
		src.forced[i] = store.Contact{JID: fmt.Sprintf("team-%d", i), Name: "Other"}
	}
	src.forced[0].Name = "Team One"
	src.forced[1].Name = "Team Two"
	b.ReportAllocs()
	for b.Loop() {
		got, err := Resolve(src, "team", 10)
		if err != nil || len(got) != 2 {
			b.Fatalf("got %d candidates, err %v", len(got), err)
		}
	}
}

type forcingSource struct {
	forced []store.Contact
}

func (f *forcingSource) SearchContacts(string, int) ([]store.Contact, error) {
	return f.forced, nil
}
func (f *forcingSource) ListGroups(string, int) ([]store.Group, error) { return nil, nil }
func (f *forcingSource) ListChats(string, int) ([]store.Chat, error)   { return nil, nil }
