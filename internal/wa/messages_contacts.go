package wa

import (
	"fmt"
	"slices"
	"strings"

	waProto "go.mau.fi/whatsmeow/binary/proto"
)

func extractContactText(m *waProto.Message, pm *ParsedMessage) {
	if contact := m.GetContactMessage(); contact != nil {
		pm.Text = ContactDisplayText(contact)
		return
	}
	if contacts := m.GetContactsArrayMessage(); contacts != nil {
		pm.Text = contactsArrayDisplayText(contacts)
	}
}

// ContactDisplayText keeps sent and synced cards identical in history.
func ContactDisplayText(contact *waProto.ContactMessage) string {
	name, phones := ContactDetails(contact)
	switch {
	case len(phones) == 0 && name == "":
		return ""
	case len(phones) == 0:
		return "Contact: " + name
	case name == "":
		return "Contact: " + strings.Join(phones, ", ")
	default:
		return fmt.Sprintf("Contact: %s (%s)", name, strings.Join(phones, ", "))
	}
}

func contactsArrayDisplayText(contacts *waProto.ContactsArrayMessage) string {
	if contacts == nil {
		return ""
	}
	var lines []string
	for _, contact := range contacts.GetContacts() {
		if line := ContactDisplayText(contact); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		if name := strings.TrimSpace(contacts.GetDisplayName()); name != "" {
			return "Contacts: " + name
		}
		return ""
	}
	if len(lines) == 1 {
		return lines[0]
	}
	return "Contacts:\n" + strings.Join(lines, "\n")
}

// ContactDetails uses FN when the display name is missing and preserves TEL order.
func ContactDetails(contact *waProto.ContactMessage) (string, []string) {
	name := strings.TrimSpace(contact.GetDisplayName())
	var phones []string
	for _, line := range unfoldedVCardLines(contact.GetVcard()) {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		field := vCardPropertyName(key)
		value = vCardUnescaper.Replace(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		switch field {
		case "FN":
			if name == "" {
				name = value
			}
		case "TEL":
			if !slices.Contains(phones, value) {
				phones = append(phones, value)
			}
		}
	}
	return name, phones
}

// iPhone cards group TEL with its label, e.g. item1.TEL;type=CELL.
func vCardPropertyName(key string) string {
	name, _, _ := strings.Cut(key, ";")
	name = strings.TrimSpace(name)
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		name = name[dot+1:]
	}
	return strings.ToUpper(name)
}

func unfoldedVCardLines(vcard string) []string {
	raw := strings.Split(strings.ReplaceAll(vcard, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if line == "" {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += strings.TrimLeft(line, " \t")
			continue
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	return lines
}

var vCardUnescaper = strings.NewReplacer(`\\`, `\`, `\,`, `,`, `\;`, `;`, `\n`, "\n", `\N`, "\n")
