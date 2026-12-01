package guard

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Exit codes shared with better-tg-cli.
const (
	ExitDenied    = 3
	ExitWritesOff = 4
)

// Error is a refusal by the write gate. Code is the process exit code.
type Error struct {
	Code   int
	Reason string
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// ExitCode returns the exit code for err: a gate refusal keeps its own code.
func ExitCode(err error) int {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Code
	}
	return 1
}

// Flag is one parsed flag of the command being run.
type Flag struct {
	Name  string
	Value string
}

// Action is the parsed command the gate is asked about.
type Action struct {
	Path  string
	Args  []string
	Flags []Flag
	// RecipientName looks up a human-readable name for a JID or phone, best effort.
	RecipientName func(value string) string
}

// outputOnlyFlags change how a result is printed or waited for, not what is sent.
var outputOnlyFlags = map[string]bool{
	"json": true, "full": true, "events": true, "timeout": true, "lock-wait": true,
	"post-send-wait": true, "help": true, "read-only": true,
}

// recipientFlags name the chat or person an outbound action targets.
var recipientFlags = map[string]bool{"to": true, "chat": true, "jid": true, "group": true, "user": true}

var labels = map[string]string{
	"to": "Кому", "chat": "Чат", "jid": "Чат", "group": "Группа", "user": "Пользователь",
	"message": "Текст", "caption": "Подпись", "file": "Файл", "filename": "Имя файла",
	"reaction": "Реакция", "id": "Сообщение", "reply-to": "Ответ на сообщение",
	"name": "Имя", "about": "О себе", "question": "Вопрос", "option": "Вариант",
}

var titles = map[string]string{
	"send text": "Отправить сообщение", "send file": "Отправить файл", "send voice": "Отправить голосовое",
	"send sticker": "Отправить стикер", "send location": "Отправить геопозицию", "send poll": "Отправить опрос",
	"send react": "Поставить реакцию", "send select": "Нажать кнопку", "send status": "Опубликовать статус",
	"messages delete": "Удалить сообщение", "messages revoke": "Удалить сообщение у всех",
	"messages edit": "Изменить сообщение", "messages forward": "Переслать сообщение",
	"chats mark-read": "Отметить чат прочитанным",
	"auth logout":     "Выйти из WhatsApp на этом устройстве", "poll vote": "Проголосовать в опросе",
}

// Options carry the parts of the run the gate needs besides the action.
type Options struct {
	// HardReadOnly is --read-only / WACLI_READONLY: no writes of any kind.
	HardReadOnly bool
}

// Check runs the write gate for one command. It returns nil when the command
// may run.
func Check(ctx context.Context, a Action, opts Options) error {
	class := effectiveClass(a)
	setCurrent(class)
	switch class {
	case Read, Local:
		if a.Path == "write-access" && len(a.Args) > 0 && opts.HardReadOnly {
			return &Error{Code: ExitWritesOff, Reason: "read_only", Msg: "read-only mode: the write mode cannot be changed"}
		}
		return nil
	}
	if opts.HardReadOnly {
		return &Error{Code: ExitWritesOff, Reason: "read_only", Msg: "read-only mode: command would intentionally modify WhatsApp or the local store"}
	}
	state, loadErr := Load()
	if state.Mode == On || state.Mode == Ask {
		if err := strictRecipients(a); err != nil {
			return err
		}
	}
	switch state.Mode {
	case On:
		return nil
	case Ask:
		return askHuman(ctx, a)
	}
	msg := "writes to WhatsApp are off; only the user can change that: tell them, do not change the mode yourself"
	if loadErr != nil {
		msg += " (" + loadErr.Error() + ")"
	}
	return &Error{Code: ExitWritesOff, Reason: "writes_off", Msg: msg}
}

// effectiveClass refines the class by flags: a sync that posts every incoming
// message to a webhook sends the user's data out, so it is outbound.
func effectiveClass(a Action) Class {
	class := Classify(a.Path)
	if class == Local && (a.Path == "sync" || a.Path == "auth" || a.Path == "accounts add") {
		for _, f := range a.Flags {
			if f.Name == "webhook" && strings.TrimSpace(f.Value) != "" {
				return Outbound
			}
		}
	}
	return class
}

func askHuman(ctx context.Context, a Action) error {
	for _, f := range a.Flags {
		if !outputOnlyFlags[f.Name] && utf8.RuneCountInString(f.Value) > maxValueRunes {
			return &Error{Code: 2, Reason: "too_long_to_review", Msg: fmt.Sprintf("--%s is longer than %d characters, too long to show the user in full; split it into shorter messages", f.Name, maxValueRunes)}
		}
	}
	prompt := Prompt{Title: "WhatsApp · " + titleFor(a.Path), Body: Describe(a), Accept: acceptLabel(a.Path)}
	answer, err := Confirm(ctx, prompt)
	switch answer {
	case Approved:
		return nil
	case NoChannel:
		msg := "this action needs the user's yes, but there is no dialog or terminal to ask in; the user runs the command in their own terminal"
		if err != nil {
			msg += " (" + err.Error() + ")"
		}
		return &Error{Code: ExitDenied, Reason: "no_human_channel", Msg: msg}
	}
	return &Error{Code: ExitDenied, Reason: "denied", Msg: "the user did not approve this action in the dialog; do not retry unless they ask again"}
}

// strictRecipients refuses names and --pick in every write mode: wacli
// resolves a name by prefix or substring and sends to a sole match, which may
// be a stranger whose display name happens to match.
func strictRecipients(a Action) error {
	for _, f := range a.Flags {
		if f.Name == "pick" {
			return &Error{Code: 2, Reason: "ambiguous_recipient", Msg: "--pick is not allowed: resolve the chat first and pass its JID"}
		}
		if recipientFlags[f.Name] && !isAddress(f.Value) {
			return &Error{Code: 2, Reason: "ambiguous_recipient", Msg: fmt.Sprintf("--%s %q is a name: pass a JID or a +E164 phone number (find it with `wacli chats list --query` or `wacli contacts search`)", f.Name, f.Value)}
		}
	}
	return nil
}

func isAddress(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	if strings.Contains(v, "@") {
		return !strings.ContainsAny(v, " \t\n")
	}
	digits := 0
	for i, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' && i == 0, r == ' ', r == '-', r == '(', r == ')', r == '.':
		default:
			return false
		}
	}
	return digits >= 6
}

func titleFor(path string) string {
	if t, ok := titles[path]; ok {
		return t
	}
	return path
}

func acceptLabel(path string) string {
	switch {
	case strings.HasPrefix(path, "send "), path == "messages forward":
		return "Отправить"
	case path == "messages delete", path == "messages revoke":
		return "Удалить"
	}
	return "Разрешить"
}

const maxValueRunes = 1500

// Describe renders the action for the human, in full where it matters.
func Describe(a Action) string {
	var b strings.Builder
	b.WriteString("Команда: wacli " + a.Path + "\n")
	flags := append([]Flag(nil), a.Flags...)
	sort.SliceStable(flags, func(i, j int) bool { return order(flags[i].Name) < order(flags[j].Name) })
	for _, f := range flags {
		if outputOnlyFlags[f.Name] {
			continue
		}
		label, ok := labels[f.Name]
		if !ok {
			label = "--" + f.Name
		}
		value := clip(f.Value)
		if recipientFlags[f.Name] && a.RecipientName != nil {
			if name := a.RecipientName(f.Value); name != "" && name != f.Value {
				value = name + " (" + f.Value + ")"
			}
		}
		if strings.Contains(value, "\n") {
			b.WriteString(label + ":\n" + value + "\n")
			continue
		}
		b.WriteString(label + ": " + value + "\n")
	}
	if len(a.Args) > 0 {
		b.WriteString("Аргументы: " + clip(strings.Join(a.Args, " ")) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func order(name string) int {
	switch {
	case recipientFlags[name]:
		return 0
	case name == "message" || name == "file" || name == "caption":
		return 1
	}
	return 2
}

func clip(v string) string {
	if utf8.RuneCountInString(v) <= maxValueRunes {
		return v
	}
	r := []rune(v)
	return string(r[:maxValueRunes]) + fmt.Sprintf("… [обрезано, всего %d символов]", len(r))
}

var current = Unknown

// StrictClassCheck enables EnsureWriteClass. Go test code that runs
// subcommands without the root hook turns it off; it has no flag or env var.
var StrictClassCheck = true

func setCurrent(c Class) { current = c }

// EnsureWriteClass is called from every write path. A command classified as a
// read that tries to write is a classification bug, so it fails closed.
func EnsureWriteClass() error {
	if StrictClassCheck && current == Read {
		return &Error{Code: ExitWritesOff, Reason: "misclassified", Msg: "internal: a command classified as read tried to write; refusing (report this as a better-wa-cli bug)"}
	}
	return nil
}
