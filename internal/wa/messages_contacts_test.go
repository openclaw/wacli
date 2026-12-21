package wa

import (
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

// iPhone contact cards group each number with its label ("item1.TEL" +
// "item1.X-ABLabel"); the grouped TEL used to be ignored, losing the number.
func TestContactDisplayTextReadsGroupedVCardProperties(t *testing.T) {
	vcard := "BEGIN:VCARD\r\n" +
		"VERSION:3.0\r\n" +
		"N:Rossi;Mario;;;\r\n" +
		"item1.FN:Mario Rossi\r\n" +
		"item1.TEL;type=CELL;type=VOICE;waid=393331234567:+39 333 123 4567\r\n" +
		"item1.X-ABLabel:Mobile\r\n" +
		"item2.TEL;type=WORK:+39 02 1234567\r\n" +
		"item2.X-ABLabel:Club\r\n" +
		"END:VCARD"

	got := ContactDisplayText(&waProto.ContactMessage{Vcard: proto.String(vcard)})
	want := "Contact: Mario Rossi (+39 333 123 4567, +39 02 1234567)"
	if got != want {
		t.Fatalf("ContactDisplayText = %q, want %q", got, want)
	}
}

func TestContactDisplayTextKeepsDisplayNameOverGroupedFN(t *testing.T) {
	got := ContactDisplayText(&waProto.ContactMessage{
		DisplayName: proto.String("Referente Club"),
		Vcard:       proto.String("BEGIN:VCARD\nitem1.FN:Mario Rossi\nitem1.TEL:+39 333 1234567\nEND:VCARD"),
	})
	if got != "Contact: Referente Club (+39 333 1234567)" {
		t.Fatalf("ContactDisplayText = %q", got)
	}
}

func TestContactDisplayTextMissingFields(t *testing.T) {
	if got := ContactDisplayText(nil); got != "" {
		t.Fatalf("missing card displayed as %q", got)
	}
	if got := ContactDisplayText(&waProto.ContactMessage{Vcard: proto.String("TEL:123\nitem1.TEL:123")}); got != "Contact: 123" {
		t.Fatalf("phone-only card displayed as %q", got)
	}
}
