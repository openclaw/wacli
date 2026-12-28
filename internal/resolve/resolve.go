package resolve

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/openclaw/wacli/internal/store"
)

type Kind string

const (
	KindContact Kind = "contact"
	KindGroup   Kind = "group"
	KindChat    Kind = "chat"
)

const (
	ScoreExact     = 100
	scorePrefix    = 60
	scoreWordStart = 30
	scoreSubstring = 10
)

type Candidate struct {
	JID    string
	Name   string
	Detail string
	Kind   Kind
	Score  int
}

type Source interface {
	SearchContacts(query string, limit int) ([]store.Contact, error)
	ListGroups(query string, limit int) ([]store.Group, error)
	ListChats(query string, limit int) ([]store.Chat, error)
}

func LooksLikePhone(input string) bool {
	s := strings.TrimSpace(input)
	if s == "" || strings.Contains(s, "@") {
		return false
	}
	hasDigit := false
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '+' && i == 0:
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		default:
			return false
		}
	}
	return hasDigit
}

func NormalizePhone(input string) string {
	var out strings.Builder
	for _, r := range strings.TrimSpace(input) {
		if r >= '0' && r <= '9' {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func Resolve(src Source, input string, limit int) ([]Candidate, error) {
	q := strings.TrimSpace(input)
	if q == "" {
		return nil, fmt.Errorf("recipient is required")
	}
	if limit <= 0 {
		limit = 10
	}

	const perSourceLimit = 10000

	contacts, err := src.SearchContacts(q, perSourceLimit)
	if err != nil {
		return nil, fmt.Errorf("search contacts: %w", err)
	}

	contactCount := len(contacts)
	seen := make(map[string]int)
	var out []Candidate
	add := func(c Candidate) {
		if strings.TrimSpace(c.JID) == "" || c.Score == 0 {
			return
		}
		if idx, ok := seen[c.JID]; ok {
			if shouldReplace(out[idx], c) {
				out[idx] = c
			}
			return
		}
		// A broad JID search can yield very few matches. Double only
		// as distinct matches arrive, up to the contact count.
		if n := len(out); n > 0 && n == cap(out) && n < contactCount {
			out = slices.Grow(out, min(n, contactCount-n))
		}
		seen[c.JID] = len(out)
		out = append(out, c)
	}

	qLower := strings.ToLower(q)

	for _, c := range contacts {
		display := pickContactName(c)
		score := rank(qLower, c.Name, c.Alias, c.Phone)
		if score == 0 && !strings.Contains(strings.ToLower(c.JID), qLower) {
			score = scoreSubstring
		}
		add(Candidate{
			JID:    c.JID,
			Name:   display,
			Detail: c.Phone,
			Kind:   KindContact,
			Score:  score,
		})
	}

	groups, err := src.ListGroups(q, perSourceLimit)
	if err != nil {
		return nil, fmt.Errorf("search groups: %w", err)
	}
	for _, g := range groups {
		add(Candidate{
			JID:    g.JID,
			Name:   g.Name,
			Detail: "group",
			Kind:   KindGroup,
			Score:  rank(qLower, g.Name),
		})
	}

	chats, err := src.ListChats(q, perSourceLimit)
	if err != nil {
		return nil, fmt.Errorf("search chats: %w", err)
	}
	for _, ch := range chats {
		add(Candidate{
			JID:    ch.JID,
			Name:   ch.Name,
			Detail: ch.Kind,
			Kind:   KindChat,
			Score:  rank(qLower, ch.Name),
		})
	}

	return rankedCandidates(out, limit), nil
}

func rankedCandidates(candidates []Candidate, limit int) []Candidate {
	if len(candidates) < 2 {
		return candidates
	}

	// Build keys after deduplication so a better match can replace a name.
	type sortKey struct {
		candidate *Candidate
		lowerName string
	}
	order := make([]sortKey, len(candidates))
	for i := range candidates {
		order[i].candidate = &candidates[i]
	}
	lowerName := func(i int) string {
		key := &order[i]
		if key.lowerName == "" {
			key.lowerName = strings.ToLower(key.candidate.Name)
		}
		return key.lowerName
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i].candidate, order[j].candidate
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if ka, kb := kindRank(a.Kind), kindRank(b.Kind); ka != kb {
			return ka < kb
		}
		// Unicode folding can equate names with different lowercase forms.
		if !strings.EqualFold(a.Name, b.Name) {
			return lowerName(i) < lowerName(j)
		}
		return a.JID < b.JID
	})

	result := make([]Candidate, min(limit, len(order)))
	for i := range result {
		result[i] = *order[i].candidate
	}
	return result
}

func shouldReplace(old, next Candidate) bool {
	if next.Score != old.Score {
		return next.Score > old.Score
	}
	return kindRank(next.Kind) < kindRank(old.Kind)
}

func kindRank(k Kind) int {
	switch k {
	case KindContact:
		return 0
	case KindGroup:
		return 1
	default:
		return 2
	}
}

func pickContactName(c store.Contact) string {
	if s := strings.TrimSpace(c.Alias); s != "" {
		return s
	}
	if s := strings.TrimSpace(c.Name); s != "" {
		return s
	}
	return strings.TrimSpace(c.Phone)
}

func rank(qLower string, haystacks ...string) int {
	best := 0
	for _, h := range haystacks {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		score := 0
		switch {
		case h == qLower:
			return ScoreExact
		case strings.HasPrefix(h, qLower):
			score = scorePrefix
		case hasWordPrefix(h, qLower):
			score = scoreWordStart
		case strings.Contains(h, qLower):
			score = scoreSubstring
		}
		if score > best {
			best = score
		}
	}
	return best
}

func hasWordPrefix(h, q string) bool {
	for word := range strings.FieldsSeq(h) {
		if strings.HasPrefix(word, q) {
			return true
		}
	}
	return false
}
