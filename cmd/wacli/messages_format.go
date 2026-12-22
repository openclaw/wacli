package main

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
)

func buttonText(button store.Button) string {
	label := strings.TrimSpace(button.DisplayText)
	target := cmp.Or(button.URL, button.PhoneNumber)
	if label == "" {
		return target
	}
	if target == "" || target == label {
		return label
	}
	return label + ": " + target
}

func messageTableText(m store.Message, text string, width int, full bool) string {
	body := tableCell(text, width, full)
	if len(m.Buttons) == 0 || m.DeletedAt != nil || m.Revoked || m.DeletedForMe {
		return body
	}
	var line strings.Builder
	line.WriteString(body)
	for _, b := range m.Buttons {
		if label := buttonText(b); label != "" {
			if line.Len() > 0 {
				line.WriteString(" · ")
			}
			line.WriteString(tableCell(label, width, full))
		}
	}
	return line.String()
}

func writeMessageRow(w io.Writer, m store.Message, text string, width int, full bool) {
	fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
		m.Timestamp.Local().Format(time.DateTime),
		tableCell(cmp.Or(m.ChatName, m.ChatJID), 24, full),
		tableCell(messageFrom(m), 18, full),
		tableCell(m.MsgID, 14, full),
		messageTableText(m, text, width, full),
	)
}

func writeMessagesList(dst io.Writer, msgs []store.Message, fullOutput bool) error {
	w := newTableWriter(dst)
	fmt.Fprintln(w, "TIME\tCHAT\tFROM\tID\tTEXT")
	for _, m := range msgs {
		writeMessageRow(w, m, messageLine(m), 80, fullOutput)
	}
	return w.Flush()
}

func writeMessagesSearch(dst io.Writer, msgs []store.Message, fullOutput bool) error {
	w := newTableWriter(dst)
	fmt.Fprintln(w, "TIME\tCHAT\tFROM\tID\tMATCH")
	for _, m := range msgs {
		match := m.Snippet
		if match == "" {
			match = messageLine(m)
		} else if q := quotePrefix(m); q != "" {
			match = q + " " + match
		}
		writeMessageRow(w, m, match, 90, fullOutput)
	}
	return w.Flush()
}

func writeMessagesStarred(dst io.Writer, msgs []store.Message, fullOutput bool) error {
	w := newTableWriter(dst)
	fmt.Fprintln(w, "STARRED\tTIME\tCHAT\tFROM\tID\tTEXT")
	for _, m := range msgs {
		fmt.Fprintf(w, "%s\t", m.StarredAt.Local().Format(time.DateTime))
		writeMessageRow(w, m, messageLine(m), 80, fullOutput)
	}
	return w.Flush()
}

func writeMessageShow(dst io.Writer, m store.Message) error {
	fmt.Fprintf(dst, "Chat: %s\n", sanitize(m.ChatJID))
	if m.ChatName != "" {
		fmt.Fprintf(dst, "Chat name: %s\n", sanitize(m.ChatName))
	}
	fmt.Fprintf(dst, "ID: %s\n", sanitize(m.MsgID))
	fmt.Fprintf(dst, "Time: %s\n", m.Timestamp.Local().Format(time.RFC3339))
	fmt.Fprintf(dst, "From: %s\n", sanitize(messageFromDetail(m)))
	if m.QuotedMsgID != "" {
		fmt.Fprintf(dst, "Quoted message: %s\n", sanitize(m.QuotedMsgID))
	}
	if m.QuotedSenderName != "" && m.QuotedSenderJID != "" {
		fmt.Fprintf(dst, "Quoted sender: %s (%s)\n", sanitize(m.QuotedSenderName), sanitize(m.QuotedSenderJID))
	} else if m.QuotedSenderJID != "" {
		fmt.Fprintf(dst, "Quoted sender: %s\n", sanitize(m.QuotedSenderJID))
	}
	if m.MediaType != "" {
		fmt.Fprintf(dst, "Media: %s\n", sanitize(m.MediaType))
	}
	if loc := m.Location; loc != nil {
		fmt.Fprintf(dst, "Coordinates: %g, %g\n", loc.Latitude, loc.Longitude)
		if loc.Name != "" && loc.Name != m.MediaCaption {
			fmt.Fprintf(dst, "Place: %s\n", sanitize(loc.Name))
		}
		if loc.Address != "" {
			fmt.Fprintf(dst, "Address: %s\n", sanitize(loc.Address))
		}
		if loc.IsLive {
			fmt.Fprintln(dst, "Live location: yes")
		}
	}
	for _, b := range m.Buttons {
		if label := buttonText(b); label != "" {
			fmt.Fprintf(dst, "Button: %s\n", sanitize(label))
		}
	}
	if m.MediaCaption != "" {
		fmt.Fprintf(dst, "Caption: %s\n", sanitize(m.MediaCaption))
	}
	if m.Filename != "" {
		fmt.Fprintf(dst, "Filename: %s\n", sanitize(m.Filename))
	}
	if m.MimeType != "" {
		fmt.Fprintf(dst, "MIME type: %s\n", sanitize(m.MimeType))
	}
	if m.LocalPath != "" {
		fmt.Fprintf(dst, "Downloaded: %s\n", sanitize(m.LocalPath))
		if !m.DownloadedAt.IsZero() {
			fmt.Fprintf(dst, "Downloaded at: %s\n", m.DownloadedAt.Local().Format(time.RFC3339))
		}
	}
	if m.IsForwarded {
		fmt.Fprintln(dst, "Forwarded: yes")
		if m.ForwardingScore > 0 {
			fmt.Fprintf(dst, "Forwarding score: %d\n", m.ForwardingScore)
		}
	}
	if m.Starred {
		fmt.Fprintln(dst, "Starred: yes")
		if !m.StarredAt.IsZero() {
			fmt.Fprintf(dst, "Starred at: %s\n", m.StarredAt.Local().Format(time.RFC3339))
		}
	}
	if m.Revoked {
		fmt.Fprintln(dst, "Deleted: yes")
	}
	if m.DeletedForMe {
		fmt.Fprintln(dst, "Deleted for me: yes")
	}
	if m.DeletedAt != nil {
		fmt.Fprintf(dst, "Deleted at: %s\n", m.DeletedAt.Local().Format(time.RFC3339))
	}
	if m.DeletionReason != "" {
		fmt.Fprintf(dst, "Deletion reason: %s\n", sanitize(m.DeletionReason))
	}
	if m.PayloadPurgedAt != nil {
		fmt.Fprintf(dst, "Payload purged at: %s\n", m.PayloadPurgedAt.Local().Format(time.RFC3339))
	}
	if m.FromMe && m.DeliveredTo > 0 {
		fmt.Fprintf(dst, "Delivered to: %d, read by: %d\n", m.DeliveredTo, m.ReadBy)
		for _, r := range m.Receipts {
			fmt.Fprintf(dst, "  %s (%s): %s %s\n", sanitize(r.RecipientName), sanitize(r.RecipientJID), sanitize(r.Status), r.Timestamp.Local().Format(time.RFC3339))
		}
	}
	body := withCaption(m, messageText(m))
	if q := quotePrefix(m); q != "" {
		body = q + "\n" + ownLine(m)
	}
	fmt.Fprintf(dst, "\n%s\n", out.SanitizeBody(body))
	if raw := messageRawText(m); raw != "" {
		fmt.Fprintf(dst, "\nRaw text:\n%s\n", out.SanitizeBody(raw))
	}
	return nil
}

func writeMessageContext(dst io.Writer, msgs []store.Message, selectedID string, fullOutput bool) error {
	w := newTableWriter(dst)
	fmt.Fprintln(w, "TIME\tFROM\tID\tTEXT")
	for _, m := range msgs {
		line := messageContextLine(m)
		if m.MsgID == selectedID {
			line = ">> " + line
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
			m.Timestamp.Local().Format(time.DateTime),
			tableCell(messageFrom(m), 18, fullOutput),
			tableCell(m.MsgID, 14, fullOutput),
			messageTableText(m, line, 100, fullOutput),
		)
	}
	return w.Flush()
}

func messageFrom(m store.Message) string {
	if m.FromMe {
		return "me"
	}
	if name := strings.TrimSpace(m.SenderName); name != "" {
		return name
	}
	return m.SenderJID
}

func messageFromDetail(m store.Message) string {
	if m.FromMe {
		return "me"
	}
	name := strings.TrimSpace(m.SenderName)
	jid := strings.TrimSpace(m.SenderJID)
	switch {
	case name != "" && jid != "" && name != jid:
		return fmt.Sprintf("%s (%s)", name, jid)
	case name != "":
		return name
	case jid != "":
		return jid
	default:
		return "(unknown)"
	}
}

func messageText(m store.Message) string {
	if m.DeletedForMe {
		return store.DeletedForMeMessageDisplayText
	}
	if m.Revoked {
		return store.DeletedMessageDisplayText
	}
	if text := strings.TrimSpace(m.DisplayText); text != "" {
		return text
	}
	if text := strings.TrimSpace(m.Text); text != "" {
		return text
	}
	if strings.TrimSpace(m.MediaType) != "" {
		return "Sent " + messageMediaLabel(m.MediaType)
	}
	return ""
}

func messageRawText(m store.Message) string {
	raw := strings.TrimSpace(m.Text)
	if raw == "" || raw == messageText(m) {
		return ""
	}
	return raw
}

func messageContextLine(m store.Message) string {
	return messageLine(m)
}

func messageLine(m store.Message) string {
	if q := quotePrefix(m); q != "" {
		return q + " " + ownLine(m)
	}
	return withCaption(m, messageText(m))
}

func quotePrefix(m store.Message) string {
	if m.Revoked || m.DeletedForMe {
		return ""
	}
	q := strings.TrimSpace(m.QuotedText)
	if q == "" {
		return ""
	}
	if who := strings.TrimSpace(m.QuotedSenderName); who != "" {
		return "> " + who + ": «" + q + "»"
	}
	return "> «" + q + "»"
}

func ownLine(m store.Message) string {
	text := messageText(m)
	if _, own, ok := replyParts(m); ok {
		text = own
	}
	return withCaption(m, text)
}

// replyParts splits a reply's display text as sync stores it ("> " + quote +
// "\n" + its own line: a media placeholder, its text, or "(message)").
func replyParts(m store.Message) (quote, own string, ok bool) {
	d := m.DisplayText
	if strings.TrimSpace(m.QuotedMsgID) == "" || m.Revoked || m.DeletedForMe || !strings.HasPrefix(d, "> ") {
		return "", "", false
	}
	own = "(message)"
	if strings.TrimSpace(m.MediaType) != "" {
		own = mediaPlaceholder(m.MediaType)
	} else if t := strings.TrimSpace(m.Text); t != "" {
		own = t
	}
	if strings.HasSuffix(d, "\n"+own) {
		return strings.TrimSpace(d[2 : len(d)-len(own)-1]), own, true
	}
	quote, own, _ = strings.Cut(d[2:], "\n")
	return strings.TrimSpace(quote), own, true
}

// Append the caption only when sync stored a placeholder as the final line.
func withCaption(m store.Message, text string) string {
	if strings.TrimSpace(m.MediaType) == "" {
		return text
	}
	placeholder := mediaPlaceholder(m.MediaType)
	if text != placeholder && !strings.HasSuffix(text, "\n"+placeholder) {
		return text
	}
	var details []string
	caption := strings.TrimSpace(m.MediaCaption)
	if caption == "" {
		caption = strings.TrimSpace(m.Text)
		if caption == placeholder || (strings.EqualFold(m.MediaType, "audio") && caption == "[Audio]") {
			caption = ""
		}
	}
	if caption != "" {
		details = append(details, caption)
	}
	if f := strings.TrimSpace(m.Filename); f != "" && strings.EqualFold(m.MediaType, "document") && caption != f {
		details = append(details, f)
	}
	if len(details) == 0 {
		return text
	}
	return text + ": " + strings.Join(details, " · ")
}

func mediaPlaceholder(mediaType string) string {
	return "Sent " + strings.ReplaceAll(messageMediaLabel(mediaType), "_", " ")
}

func messageMediaLabel(mediaType string) string {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if mt == "" {
		return "message"
	}
	return mt
}
