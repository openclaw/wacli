package main

import (
	"context"
	"fmt"
	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"os"
)

func newMessagesEditsCmd(flags *rootFlags) *cobra.Command {
	var chat, id string
	cmd := &cobra.Command{Use: "edits", Short: "Read retained previous text versions of a message", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if chat == "" || id == "" {
			return fmt.Errorf("--chat and --id are required")
		}
		ctx, cancel := withTimeout(context.Background(), flags)
		defer cancel()
		a, lk, err := newApp(ctx, flags, false, false)
		if err != nil {
			return err
		}
		defer closeApp(a, lk)
		chat, err = localMessageIdentifier(a.DB(), chat, true)
		if err != nil {
			return err
		}
		versions, err := a.DB().MessageEditHistory(chat, id)
		if err != nil {
			return err
		}
		if flags.asJSON {
			return out.WriteJSON(os.Stdout, versions)
		}
		w := newTableWriter(os.Stdout)
		fmt.Fprintln(w, "REVISION\tREPLACED AT\tTEXT\tCAPTION\tTRUNCATED")
		for _, v := range versions {
			fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%t\n", v.ID, v.ReplacedAt, sanitize(v.Text), sanitize(v.MediaCaption), v.Truncated)
		}
		return w.Flush()
	}}
	cmd.Flags().StringVar(&chat, "chat", "", "chat JID")
	cmd.Flags().StringVar(&id, "id", "", "message ID")
	return cmd
}
