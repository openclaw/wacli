package passkey

import (
	"context"
	"io"
	"testing"
	"time"
)

// replyOnEmit answers a prompt the moment it is published, as an external
// --events renderer may.
type replyOnEmit struct {
	t     *testing.T
	in    io.Writer
	reply string
}

func (r replyOnEmit) Enabled() bool { return true }

func (r replyOnEmit) Emit(string, map[string]any) error {
	if _, err := io.WriteString(r.in, r.reply+"\n"); err != nil {
		r.t.Error(err)
	}
	time.Sleep(20 * time.Millisecond) // let the reader hand the line on
	return nil
}

func TestBrowserAcceptsReplySentAsPromptIsPublished(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	lines := NewLineReader(pr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// An earlier prompt has already started the reader.
	go func() { _, _ = io.WriteString(pw, "earlier\n") }()
	if _, err := lines.ReadLine(ctx); err != nil {
		t.Fatal(err)
	}

	reply := `{"rawId":"YQ","clientDataJSON":"Yg","authenticatorData":"Yw","signature":"ZA"}`
	b := &Browser{Lines: lines, Events: replyOnEmit{t: t, in: pw, reply: reply}}
	if _, err := b.Assert(ctx, AssertRequest{RPID: "whatsapp.com", Challenge: []byte("c")}); err != nil {
		t.Fatalf("Assert: %v", err)
	}
}
