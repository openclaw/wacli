// Package guard decides whether a command may touch WhatsApp on the user's
// behalf. It is the better-wa-cli write gate: outbound actions need the write
// mode the user chose and, in "ask" mode, a human yes for the exact action.
package guard

import "strings"

// Class says what a command can affect.
type Class int

const (
	// Unknown commands are treated as Outbound (fail closed).
	Unknown Class = iota
	// Read only reads the local store or WhatsApp without changing anything.
	Read
	// Local changes the local mirror (including deleting from it) or asks the
	// user's own phone for data; nothing is visible to other people.
	Local
	// Outbound is visible to other people or changes the account: sends,
	// edits, deletes for everyone, group admin, profile, read receipts, logout.
	Outbound
)

// classes maps a command path without the leading "wacli " to its class.
// Every runnable command must be listed; TestEveryCommandIsClassified walks
// the cobra tree so a command added upstream fails the build until it is
// classified here.
var classes = map[string]Class{
	"":           Read,
	"help":       Read,
	"version":    Read,
	"docs":       Read,
	"completion": Read,

	"accounts list":   Read,
	"accounts show":   Read,
	"accounts add":    Local,
	"accounts use":    Local,
	"accounts remove": Local,

	"auth":        Local,
	"auth status": Read,
	"auth logout": Outbound,

	"doctor":  Local,
	"onboard": Local,
	"sync":    Local,

	"calls list": Read,

	"channels list":  Local,
	"channels info":  Local,
	"channels join":  Outbound,
	"channels leave": Outbound,

	"chats list":        Read,
	"chats show":        Read,
	"chats cleanup":     Local,
	"chats archive":     Outbound,
	"chats unarchive":   Outbound,
	"chats mark-read":   Outbound,
	"chats mark-unread": Outbound,
	"chats mute":        Outbound,
	"chats unmute":      Outbound,
	"chats pin":         Outbound,
	"chats unpin":       Outbound,

	"contacts search":        Read,
	"contacts show":          Read,
	"contacts resolve":       Read,
	"contacts refresh":       Local,
	"contacts import-system": Local,
	"contacts check":         Local,
	"contacts alias set":     Local,
	"contacts alias rm":      Local,
	"contacts tags add":      Local,
	"contacts tags rm":       Local,
	"contacts save":          Outbound,

	"groups list":                 Read,
	"groups participants list":    Read,
	"groups requests list":        Read,
	"groups info":                 Local,
	"groups refresh":              Local,
	"groups prune":                Local,
	"groups create":               Outbound,
	"groups join":                 Outbound,
	"groups leave":                Outbound,
	"groups rename":               Outbound,
	"groups description":          Outbound,
	"groups topic":                Outbound,
	"groups announce-only":        Outbound,
	"groups locked":               Outbound,
	"groups invite link get":      Outbound,
	"groups invite link revoke":   Outbound,
	"groups participants add":     Outbound,
	"groups participants remove":  Outbound,
	"groups participants promote": Outbound,
	"groups participants demote":  Outbound,
	"groups requests approve":     Outbound,
	"groups requests reject":      Outbound,

	"history coverage": Read,
	"history fill":     Local,
	"history backfill": Local,

	"media download": Local,
	"media backfill": Local,
	"media retry":    Local,

	"messages list":    Read,
	"messages search":  Read,
	"messages show":    Read,
	"messages context": Read,
	"messages starred": Read,
	"messages export":  Read,
	"messages changes": Read,
	"messages delete":  Outbound,
	"messages edit":    Outbound,
	"messages forward": Outbound,
	"messages revoke":  Outbound,
	"messages purge":   Local,

	"poll show":  Read,
	"poll vote":  Outbound,
	"polls list": Read,

	"presence subscribe": Local,
	"presence typing":    Outbound,
	"presence paused":    Outbound,

	"profile get-about":      Local,
	"profile picture-info":   Local,
	"profile business":       Local,
	"profile set-about":      Outbound,
	"profile set-name":       Outbound,
	"profile set-picture":    Outbound,
	"profile remove-picture": Outbound,

	"send text":     Outbound,
	"send file":     Outbound,
	"send voice":    Outbound,
	"send sticker":  Outbound,
	"send location": Outbound,
	"send poll":     Outbound,
	"send react":    Outbound,
	"send select":   Outbound,
	"send status":   Outbound,

	"store stats":   Read,
	"store cleanup": Local,

	"write-access": Read,
	"inbox":        Read,
}

// Classify returns the class of a command path such as "send text". Shell
// completion helpers and completion scripts are reads; anything unlisted is
// Unknown and handled as Outbound.
func Classify(path string) Class {
	path = strings.TrimSpace(path)
	if c, ok := classes[path]; ok {
		return c
	}
	first, _, _ := strings.Cut(path, " ")
	switch first {
	case "completion", "help", "__complete", "__completeNoDesc":
		return Read
	}
	return Unknown
}
