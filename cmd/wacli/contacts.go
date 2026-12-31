package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
)

func newContactsCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "contacts",
		Short: "Search and manage local contact metadata",
	}
	cmd.AddCommand(newContactsSearchCmd(flags))
	cmd.AddCommand(newContactsShowCmd(flags))
	cmd.AddCommand(newContactsResolveCmd(flags))
	cmd.AddCommand(newContactsCheckCmd(flags))
	cmd.AddCommand(newContactsRefreshCmd(flags))
	cmd.AddCommand(newContactsImportSystemCmd(flags))
	cmd.AddCommand(newContactsSaveCmd(flags))
	cmd.AddCommand(newContactsBlockCmd(flags, true))
	cmd.AddCommand(newContactsBlockCmd(flags, false))
	cmd.AddCommand(newContactsAliasCmd(flags))
	cmd.AddCommand(newContactsTagsCmd(flags))
	return cmd
}

func newContactsSearchCmd(flags *rootFlags) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search contacts (from synced metadata)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, false, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			cs, err := searchContactsForDisplay(ctx, a, args[0], limit)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, cs)
			}

			fullOutput := fullTableOutput(flags.fullOutput)
			w := newTableWriter(os.Stdout)
			fmt.Fprintln(w, "ALIAS\tNAME\tPHONE\tJID")
			for _, c := range cs {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
					tableCell(c.Alias, 18, fullOutput),
					tableCell(c.Name, 24, fullOutput),
					tableCell(c.Phone, 14, fullOutput),
					c.JID,
				)
			}
			_ = w.Flush()
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "limit results")
	return cmd
}

func newContactsShowCmd(flags *rootFlags) *cobra.Command {
	var jid string
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show one contact",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jid) == "" {
				return fmt.Errorf("--jid is required")
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, false, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			c, err := getContactForDisplay(ctx, a, jid)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, c)
			}

			fmt.Fprintf(os.Stdout, "JID: %s\n", sanitize(c.JID))
			if c.Phone != "" {
				fmt.Fprintf(os.Stdout, "Phone: %s\n", sanitize(c.Phone))
			}
			if c.Name != "" {
				fmt.Fprintf(os.Stdout, "Name: %s\n", sanitize(c.Name))
			}
			if c.Alias != "" {
				fmt.Fprintf(os.Stdout, "Alias: %s\n", sanitize(c.Alias))
			}
			if c.SystemName != "" {
				fmt.Fprintf(os.Stdout, "System Name: %s\n", sanitize(c.SystemName))
			}
			if len(c.Tags) > 0 {
				tags := make([]string, 0, len(c.Tags))
				for _, tag := range c.Tags {
					tags = append(tags, sanitize(tag))
				}
				fmt.Fprintf(os.Stdout, "Tags: %s\n", strings.Join(tags, ", "))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&jid, "jid", "", "contact JID")
	return cmd
}

func newContactsRefreshCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "refresh",
		Short: "Import contacts from whatsmeow store into local DB",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := flags.requireWritable(); err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, true)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.OpenWA(); err != nil {
				return err
			}
			cs, err := a.WA().GetAllContacts(ctx)
			if err != nil {
				return err
			}

			var count int
			for jid, info := range cs {
				jid = canonicalCLIJID(jid)
				if err := a.DB().UpsertContact(
					jid.String(),
					jid.User,
					info.PushName,
					info.FullName,
					info.FirstName,
					info.BusinessName,
				); err != nil {
					return fmt.Errorf("upsert contact %s: %w", jid.String(), err)
				}
				count++
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{"contacts": count})
			}
			fmt.Fprintf(os.Stdout, "Imported %d contacts.\n", count)
			return nil
		},
	}
	return cmd
}

func newContactsAliasCmd(flags *rootFlags) *cobra.Command {
	var jid, alias string
	cmd := &cobra.Command{Use: "alias", Short: "Manage local aliases"}
	cmd.PersistentFlags().StringVar(&jid, "jid", "", "contact JID")
	cmd.PersistentFlags().StringVar(&alias, "alias", "", "alias")
	cmd.AddCommand(&cobra.Command{
		Use:   "set",
		Short: "Set alias",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jid) == "" || strings.TrimSpace(alias) == "" {
				return fmt.Errorf("--jid and --alias are required")
			}
			return updateContactMetadata(flags, jid, map[string]any{"alias": alias}, func(db *store.DB, jids []string) error {
				return db.SetAlias(jids, alias)
			})
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "rm",
		Short: "Remove alias",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jid) == "" {
				return fmt.Errorf("--jid is required")
			}
			return updateContactMetadata(flags, jid, map[string]any{"removed": true}, (*store.DB).RemoveAlias)
		},
	})
	return cmd
}

func newContactsTagsCmd(flags *rootFlags) *cobra.Command {
	var jid, tag string
	cmd := &cobra.Command{Use: "tags", Short: "Manage local tags"}
	cmd.PersistentFlags().StringVar(&jid, "jid", "", "contact JID")
	cmd.PersistentFlags().StringVar(&tag, "tag", "", "tag")
	run := func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(jid) == "" || strings.TrimSpace(tag) == "" {
			return fmt.Errorf("--jid and --tag are required")
		}
		result := map[string]any{"tag": tag}
		update := (*store.DB).AddTag
		if cmd.Name() == "rm" {
			result["removed"] = true
			update = (*store.DB).RemoveTag
		}
		return updateContactMetadata(flags, jid, result, func(db *store.DB, jids []string) error {
			return update(db, jids, tag)
		})
	}
	cmd.AddCommand(&cobra.Command{Use: "add", Short: "Add tag", RunE: run})
	cmd.AddCommand(&cobra.Command{Use: "rm", Short: "Remove tag", RunE: run})
	return cmd
}

func updateContactMetadata(flags *rootFlags, jid string, result map[string]any, update func(*store.DB, []string) error) error {
	if err := flags.requireWritable(); err != nil {
		return err
	}
	ctx, cancel := withTimeout(context.Background(), flags)
	defer cancel()
	a, lk, err := newApp(ctx, flags, true, false)
	if err != nil {
		return err
	}
	defer closeApp(a, lk)
	jids, err := contactMetadataJIDs(ctx, a, jid)
	if err != nil {
		return err
	}
	if err := update(a.DB(), jids); err != nil {
		return err
	}
	if flags.asJSON {
		result["jid"] = jid
		return out.WriteJSON(os.Stdout, result)
	}
	fmt.Fprintln(os.Stdout, "OK")
	return nil
}
