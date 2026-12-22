package syscontacts

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
)

const MaxContactsDecodeBytes = 10 << 20

var errContactsExportTooLarge = fmt.Errorf("contacts export too large; maximum size is %d bytes", MaxContactsDecodeBytes)

type Contact struct {
	FirstName string   `json:"first_name"`
	LastName  string   `json:"last_name"`
	FullName  string   `json:"full_name"`
	Phones    []string `json:"phones"`
}

func (c Contact) Name() string {
	if name := strings.TrimSpace(c.FullName); name != "" {
		return name
	}
	return strings.TrimSpace(c.FirstName + " " + c.LastName)
}

func Decode(r io.Reader) ([]Contact, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxContactsDecodeBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxContactsDecodeBytes {
		return nil, errContactsExportTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var contacts []Contact
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &contacts); err != nil {
			return nil, err
		}
		return contacts, nil
	}

	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var c Contact
		if err := json.Unmarshal(line, &c); err != nil {
			return nil, err
		}
		contacts = append(contacts, c)
	}
	return contacts, scanner.Err()
}

func PhoneToName(contacts []Contact) map[string]string {
	out := map[string]string{}
	for _, c := range contacts {
		name := c.Name()
		if name == "" {
			continue
		}
		for _, phone := range c.Phones {
			normalized := NormalizePhone(phone)
			if len(normalized) < 7 {
				continue
			}
			if _, exists := out[normalized]; !exists {
				out[normalized] = name
			}
		}
	}
	return out
}

func NormalizePhone(phone string) string {
	var b strings.Builder
	for _, r := range phone {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimPrefix(b.String(), "00")
}
