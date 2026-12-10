package main

import (
	"context"
	"fmt"
	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"os"
)

func newLabelsCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "labels", Short: "Read and manage WhatsApp Lists (labels)"}
	list := &cobra.Command{Use: "list", Short: "List observed, non-deleted Lists without connecting", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := withTimeout(context.Background(), flags)
		defer cancel()
		a, lk, err := newApp(ctx, flags, false, false)
		if err != nil {
			return err
		}
		defer closeApp(a, lk)
		labels, err := a.DB().ListLabels()
		if err != nil {
			return err
		}
		if flags.asJSON {
			return out.WriteJSON(os.Stdout, map[string]any{"coverage": "observed_partial", "labels": labels})
		}
		fmt.Fprintln(os.Stderr, "Observed Lists only; missing entries or associations do not prove absence on the phone.")
		w := newTableWriter(os.Stdout)
		fmt.Fprintln(w, "ID\tNAME\tTYPE\tACTIVE")
		for _, l := range labels {
			fmt.Fprintf(w, "%s\t%s\t%s\t%t\n", l.ID, l.Name, l.Type, l.Active)
		}
		return w.Flush()
	}}
	var id string
	show := &cobra.Command{Use: "show", Short: "Read observed chat and message associations for a List", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if id == "" {
			return fmt.Errorf("--id is required")
		}
		ctx, cancel := withTimeout(context.Background(), flags)
		defer cancel()
		a, lk, err := newApp(ctx, flags, false, false)
		if err != nil {
			return err
		}
		defer closeApp(a, lk)
		associations, err := a.DB().LabelAssociations(id)
		if err != nil {
			return err
		}
		if flags.asJSON {
			return out.WriteJSON(os.Stdout, map[string]any{"coverage": "observed_partial", "label_id": id, "associations": associations})
		}
		fmt.Fprintln(os.Stderr, "Observed explicit associations only; dynamic filter membership is not computed.")
		w := newTableWriter(os.Stdout)
		fmt.Fprintln(w, "CHAT JID\tMESSAGE ID")
		for _, a := range associations {
			fmt.Fprintf(w, "%s\t%s\n", a.ChatJID, a.MessageID)
		}
		return w.Flush()
	}}
	show.Flags().StringVar(&id, "id", "", "exact List ID from labels list")
	cmd.AddCommand(list, show, newLabelsCreateCmd(flags), newLabelsEditCmd(flags), newLabelsDeleteCmd(flags))
	return cmd
}
