package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/guard"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// forkVersionSuffix marks builds of the better-wa-cli fork.
const forkVersionSuffix = "+bwa.2"

func commandPath(cmd *cobra.Command) string {
	return strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()))
}

func guardAction(cmd *cobra.Command, args []string, flags *rootFlags) guard.Action {
	a := guard.Action{Path: commandPath(cmd), Args: args}
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			for _, v := range sv.GetSlice() {
				a.Flags = append(a.Flags, guard.Flag{Name: f.Name, Value: v})
			}
			return
		}
		a.Flags = append(a.Flags, guard.Flag{Name: f.Name, Value: f.Value.String()})
	})
	a.RecipientName = func(v string) string { return recipientName(flags, v) }
	return a
}

func runWriteGuard(cmd *cobra.Command, args []string, flags *rootFlags) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	return guard.Check(ctx, guardAction(cmd, args, flags), guard.Options{HardReadOnly: flags.isReadOnly()})
}

// recipientName finds the local chat or contact name for a JID or phone, so
// the user sees who a message goes to. Best effort: any failure shows the raw value.
func recipientName(flags *rootFlags, value string) string {
	jid, err := wa.ParseUserOrJID(value)
	if err != nil {
		return ""
	}
	dir, err := resolveStoreDir(flags)
	if err != nil {
		return ""
	}
	dbPath := filepath.Join(dir, "wacli.db")
	if _, err := os.Stat(dbPath); err != nil {
		return ""
	}
	db, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return ""
	}
	defer db.Close()
	if chat, err := db.GetChat(jid.String()); err == nil && strings.TrimSpace(chat.Name) != "" {
		return chat.Name
	}
	if c, err := db.GetContact(jid.String()); err == nil {
		for _, n := range []string{c.Alias, c.SystemName, c.Name} {
			if strings.TrimSpace(n) != "" {
				return n
			}
		}
	}
	return ""
}

func newWriteAccessCmd(flags *rootFlags) *cobra.Command {
	var forDuration time.Duration
	cmd := &cobra.Command{
		Use:   "write-access [off|ask|on]",
		Short: "Show or set whether wacli may act on WhatsApp (off, ask each time, on)",
		Long: "Without an argument, prints the write mode. Outbound actions (send, edit, delete, group admin,\n" +
			"profile, read receipts, logout) need it: off refuses them (the default), ask shows each one in a\n" +
			"dialog and runs it only on the user's yes, on runs them without asking. Switching to ask\n" +
			"or on is confirmed by the user in a macOS dialog. Reads and syncing the local mirror always work.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var (
				st  guard.State
				err error
			)
			if len(args) == 0 {
				st, err = guard.Load()
			} else {
				var m guard.Mode
				m, err = guard.ParseMode(args[0])
				if err != nil {
					return err
				}
				ctx := cmd.Context()
				if ctx == nil {
					ctx = context.Background()
				}
				st, err = guard.SetMode(ctx, m, forDuration)
			}
			if err != nil {
				return err
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, st)
			}
			line := "write mode: " + string(st.Mode)
			if !st.Until.IsZero() {
				line += " until " + st.Until.Local().Format(time.RFC3339)
			}
			if !st.Protected {
				line += " (not tamper-proof: any process of this user can change it)"
			}
			_, err = os.Stdout.WriteString(line + "\n")
			return err
		},
	}
	cmd.Flags().DurationVar(&forDuration, "for", 0, "how long the mode lasts, e.g. 2h (default: until changed)")
	return cmd
}
