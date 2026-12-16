package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

func newGroupsInfoCmd(flags *rootFlags) *cobra.Command {
	var jidStr string
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Fetch group info (live) and update local DB",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jidStr) == "" {
				return fmt.Errorf("--jid is required")
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			gjid, err := parseGroupJID(jidStr)
			if err != nil {
				return err
			}

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				// A running `sync --follow` holds the store lock: ask it, on
				// its live connection, instead of failing.
				resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
					Kind: groupInfoKind,
					To:   gjid.String(),
				})
				if !delegated {
					return err
				}
				if delegateErr != nil {
					return explainGroupDelegateError(delegateErr, groupInfoKind, "groups info")
				}
				if resp.Group == nil {
					return fmt.Errorf("group info not found for %s", gjid.String())
				}
				warnGroupInfoStoreFailure(os.Stderr, gjid.String(), resp.StoreWarning)
				warnGroupInfoSuperseded(os.Stderr, gjid.String(), resp.GroupInfoSuperseded)
				return writeGroupInfoResult(flags, resp.Group)
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}

			info, err := lookupGroupInfo(ctx, a.WA(), gjid)
			if err != nil {
				return err
			}
			if err := persistGroupInfo(ctx, a.DB(), a.WA(), info); err != nil {
				warnGroupInfoStoreFailure(os.Stderr, gjid.String(), err.Error())
			}
			return writeGroupInfoResult(flags, info)
		},
	}
	cmd.Flags().StringVar(&jidStr, "jid", "", "group JID (…@g.us)")
	return cmd
}

// writeGroupInfoResult prints the same group info on the direct and the
// delegated path.
func writeGroupInfoResult(flags *rootFlags, info *types.GroupInfo) error {
	if flags.asJSON {
		return out.WriteJSON(os.Stdout, info)
	}
	fmt.Fprintf(os.Stdout, "JID: %s\nName: %s\nOwner: %s\nType: %s\n",
		info.JID.String(),
		sanitize(info.GroupName.Name),
		info.OwnerJID.String(),
		groupKindLabel(info.IsParent, info.LinkedParentJID.String()),
	)
	if !info.LinkedParentJID.IsEmpty() {
		fmt.Fprintf(os.Stdout, "Parent: %s\n", info.LinkedParentJID.String())
	}
	fmt.Fprintf(os.Stdout, "Created: %s\nParticipants: %d\n",
		info.GroupCreated.Local().Format(time.RFC3339),
		len(info.Participants),
	)
	return nil
}

func newGroupsRenameCmd(flags *rootFlags) *cobra.Command {
	var jidStr string
	var name string
	cmd := &cobra.Command{
		Use:   "rename",
		Short: "Rename group",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jidStr) == "" || strings.TrimSpace(name) == "" {
				return fmt.Errorf("--jid and --name are required")
			}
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

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}

			gjid, err := types.ParseJID(jidStr)
			if err != nil {
				return err
			}
			if err := a.WA().SetGroupName(ctx, gjid, name); err != nil {
				return err
			}
			if info, err := a.WA().GetGroupInfo(ctx, gjid); err == nil && info != nil {
				_ = persistGroupInfo(ctx, a.DB(), a.WA(), info)
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{"jid": gjid.String(), "name": name})
			}
			fmt.Fprintln(os.Stdout, "OK")
			return nil
		},
	}
	cmd.Flags().StringVar(&jidStr, "jid", "", "group JID (…@g.us)")
	cmd.Flags().StringVar(&name, "name", "", "new name")
	return cmd
}

func newGroupsLeaveCmd(flags *rootFlags) *cobra.Command {
	var jidStr string
	cmd := &cobra.Command{
		Use:   "leave",
		Short: "Leave a group",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jidStr) == "" {
				return fmt.Errorf("--jid is required")
			}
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

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			gjid, err := types.ParseJID(jidStr)
			if err != nil {
				return err
			}
			if err := a.WA().LeaveGroup(ctx, gjid); err != nil {
				return err
			}
			_ = a.DB().MarkGroupLeft(gjid.String(), time.Now().UTC())
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{"jid": gjid.String(), "left": true})
			}
			fmt.Fprintln(os.Stdout, "OK")
			return nil
		},
	}
	cmd.Flags().StringVar(&jidStr, "jid", "", "group JID (…@g.us)")
	return cmd
}
