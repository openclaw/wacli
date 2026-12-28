package wa

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/out"
	signalLog "go.mau.fi/libsignal/logger"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// libsignal has a separate process-global logger that defaults to stdout.
// Install it once, before any session work or concurrent logging can start.
func init() {
	var logger signalLog.Loggable = libsignalLogger{}
	signalLog.Setup(&logger)
}

var libsignalEvents atomic.Pointer[out.EventWriter]

// SetLibsignalEvents selects the process-wide diagnostic sink before a command runs.
func SetLibsignalEvents(events *out.EventWriter) {
	libsignalEvents.Store(events)
}

type libsignalLogger struct{}

// Debug can contain keys and ciphertext. Info has no production callers in
// libsignal v0.2.2. Neither level is enabled, including via Configure("all").
func (libsignalLogger) Debug(string, string) {}
func (libsignalLogger) Info(string, string)  {}
func (libsignalLogger) Configure(string)     {}

func (l libsignalLogger) Warning(caller, message string) { l.output("warning", caller, message) }
func (l libsignalLogger) Error(caller, message string)   { l.output("error", caller, message) }

func (libsignalLogger) output(level, caller, message string) {
	message = safeLibsignalMessage(message)
	if events := libsignalEvents.Load(); events.Enabled() {
		// Even ERROR may describe a failed attempt before a successful fallback,
		// not a terminal command error. Preserve its level inside a warning event.
		_ = events.Emit("warning", map[string]any{
			"code": "libsignal_diagnostic", "level": level, "source": "libsignal",
			"caller": caller, "message": message,
		})
		return
	}
	_ = out.WriteError(os.Stderr, false, fmt.Errorf("[libsignal %s] %s: %s", level, caller, message))
}

func safeLibsignalMessage(message string) string {
	// Error details can include raw input (e.g. bytehelper.SplitThree).
	// Retain only known operation labels, never their dynamic suffixes.
	operation, _, _ := strings.Cut(message, ":")
	switch operation {
	case "Error getting receiverchain",
		"Unable to get plain text from ciphertext", "Unable to decrypt message with state",
		"Unable to get or create chain key", "Unable to get or create message keys",
		"Unable to verify ciphertext mac", "Error split signal message",
		"Error serializing signal message", "Error deserializing signal message",
		"Error serializing prekey signal message", "Error deserializing prekey signal message",
		"Error serializing senderkey distribution message", "Error deserializing senderkey distribution message",
		"Error deserializing senderkey message",
		"Error serializing signed prekey record", "Error deserializing signed prekey record",
		"Error serializing prekey record", "Error deserializing prekey record",
		"Error serializing session state", "Error deserializing session state",
		"Error serializing session", "Error deserializing session":
		return operation + " (details redacted)"
	}
	// The warning on session fallback can consist of a bare error.
	switch message {
	case "uninitialized session", "wrong message version", "mismatching MAC in signal message",
		"message index is over 2000 messages into the future", "received message with old counter":
		return message
	default:
		return "Signal diagnostic (details redacted)"
	}
}

type whatsmeowLogger struct {
	module        string
	min           int
	w             io.Writer
	mu            *sync.Mutex
	onError       func(string, ...any)
	onMessageAck  func(string)
	onMessageSend func(string)
}

var _ waLog.Logger = (*whatsmeowLogger)(nil)

var whatsmeowLogLevels = map[string]int{
	"":      -1,
	"DEBUG": 0,
	"INFO":  1,
	"WARN":  2,
	"ERROR": 3,
}

func newWhatsmeowLogger(module, minLevel string, w io.Writer) *whatsmeowLogger {
	if w == nil {
		w = io.Discard
	}
	min, ok := whatsmeowLogLevels[strings.ToUpper(minLevel)]
	if !ok {
		min = whatsmeowLogLevels["ERROR"]
	}
	return &whatsmeowLogger{
		module: module,
		min:    min,
		w:      w,
		mu:     &sync.Mutex{},
	}
}

func (l *whatsmeowLogger) Errorf(msg string, args ...any) {
	if l.onError != nil {
		l.onError(msg, args...)
	}
	l.outputf("ERROR", msg, args...)
}
func (l *whatsmeowLogger) Warnf(msg string, args ...any) { l.outputf("WARN", msg, args...) }
func (l *whatsmeowLogger) Infof(msg string, args ...any) { l.outputf("INFO", msg, args...) }
func (l *whatsmeowLogger) Debugf(msg string, args ...any) {
	if l.module == "Client/Send" && len(args) == 1 {
		if n, ok := args[0].(*waBinary.Node); ok && n != nil {
			id, ok := n.Attrs["id"].(string)
			switch {
			// The pinned SDK emits no recovery-complete event. Its send logger
			// sees the message ack after synchronous recovery finishes or is skipped.
			case ok && l.onMessageAck != nil && n.Tag == "ack" && n.Attrs["class"] == "message":
				l.onMessageAck(id)
			// It also sees each message right before it is written to the socket.
			case ok && l.onMessageSend != nil && n.Tag == "message":
				l.onMessageSend(id)
			}
		}
	}
	l.outputf("DEBUG", msg, args...)
}

func (l *whatsmeowLogger) Sub(module string) waLog.Logger {
	return &whatsmeowLogger{
		module:        fmt.Sprintf("%s/%s", l.module, module),
		min:           l.min,
		w:             l.w,
		mu:            l.mu,
		onError:       l.onError,
		onMessageAck:  l.onMessageAck,
		onMessageSend: l.onMessageSend,
	}
}

func (l *whatsmeowLogger) outputf(level, msg string, args ...any) {
	levelValue, ok := whatsmeowLogLevels[level]
	if !ok || levelValue < l.min {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.w, "%s [%s %s] %s\n", time.Now().Format("15:04:05.000"), l.module, level, out.SanitizeBody(fmt.Sprintf(msg, args...)))
}

// The pinned SDK reports rejected phone codes as this missing key, without an
// event. Ignore transient failures sharing the log template; never render details.
func (c *Client) observePairCodeFailure(format string, args ...any) {
	if format != "Failed to handle code pair notification: %s" {
		return
	}
	if len(args) != 1 {
		return
	}
	err, ok := args[0].(error)
	var missing *whatsmeow.ElementMissingError
	if !ok || !errors.As(err, &missing) || missing.Tag != "link_code_pairing_wrapped_primary_ephemeral_pub" {
		return
	}
	c.mu.Lock()
	failure := c.pairCodeFailure
	c.mu.Unlock()
	if failure != nil {
		select {
		case failure <- struct{}{}:
		default:
		}
	}
}

type phoneRecoveryWait struct {
	id    string
	until time.Time
}

func (c *Client) observePhoneRecovery(evt any) {
	switch v := evt.(type) {
	case *events.Message, *events.Receipt, *events.OfflineSyncCompleted, *events.Disconnected, *events.Connected:
		c.phoneRecovery.Store(nil)
	case *events.UndecryptableMessage:
		if v != nil && v.UnavailableType != events.UnavailableTypeViewOnce && v.UnavailableType != events.UnavailableTypeSenderDrop {
			// Bound the idle hint by the SDK's peer request timeout even if a
			// future version removes the log hook or a socket write fails.
			c.phoneRecovery.Store(&phoneRecoveryWait{id: v.Info.ID, until: time.Now().Add(75 * time.Second)})
		} else {
			c.phoneRecovery.Store(nil)
		}
	}
}

func (c *Client) finishPhoneRecovery(id string) {
	if p := c.phoneRecovery.Load(); p != nil && p.id == id {
		c.phoneRecovery.CompareAndSwap(p, nil)
	}
}

func (c *Client) PhoneRecoveryPending() bool {
	p := c.phoneRecovery.Load()
	return p != nil && time.Now().Before(p.until)
}
