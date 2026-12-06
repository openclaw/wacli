package wa

import "testing"

func TestEditedTextCarriesMentions(t *testing.T) {
	plain := editedText("fixed", nil)
	if plain.GetConversation() != "fixed" || plain.GetExtendedTextMessage() != nil {
		t.Fatalf("edit without mentions = %v", plain)
	}

	mentioned := editedText("fixed @15550000001", []string{"15550000001@s.whatsapp.net"})
	ext := mentioned.GetExtendedTextMessage()
	if mentioned.GetConversation() != "" || ext.GetText() != "fixed @15550000001" {
		t.Fatalf("edit with mentions = %v", mentioned)
	}
	if got := ext.GetContextInfo().GetMentionedJID(); len(got) != 1 || got[0] != "15550000001@s.whatsapp.net" {
		t.Fatalf("mentioned JIDs = %q", got)
	}
}
