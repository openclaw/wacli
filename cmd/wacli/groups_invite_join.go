package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
)

func newGroupsInviteCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Manage group invite links",
	}
	cmd.AddCommand(newGroupsInviteLinkCmd(flags))
	return cmd
}

func newGroupsInviteLinkCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "link",
		Short: "Get or revoke invite links",
	}
	cmd.AddCommand(newGroupsInviteActionCmd(flags, "get", "Get invite link", false))
	cmd.AddCommand(newGroupsInviteActionCmd(flags, "revoke", "Revoke/reset invite link", true))
	return cmd
}

func newGroupsInviteActionCmd(flags *rootFlags, use, short string, reset bool) *cobra.Command {
	var jidStr string
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(jidStr) == "" {
				return fmt.Errorf("--jid is required")
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			gjid, err := parseGroupJID(jidStr)
			if err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, err error) error {
				resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
					Kind:             groupInviteLinkKind,
					To:               gjid.String(),
					GroupResetInvite: reset,
				})
				if delegated {
					if delegateErr != nil {
						return explainGroupDelegateError(delegateErr, groupInviteLinkKind, "groups invite link")
					}
					return writeGroupInviteLinkResult(flags, resp.To, resp.Link, reset)
				}
				return err
			})
			if a == nil {
				return err
			}
			defer closeApp(a, lk)

			if err := connectAuthenticated(ctx, a); err != nil {
				return err
			}
			link, err := a.WA().GetGroupInviteLink(ctx, gjid, reset)
			if err != nil {
				return err
			}
			return writeGroupInviteLinkResult(flags, gjid.String(), link, reset)
		},
	}
	cmd.Flags().StringVar(&jidStr, "jid", "", "group JID (…@g.us)")
	return cmd
}

func newGroupsJoinCmd(flags *rootFlags) *cobra.Command {
	var code string
	cmd := &cobra.Command{
		Use:   "join",
		Short: "Join group by invite code",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(code) == "" {
				return fmt.Errorf("--code is required")
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := openLiveApp(ctx, flags)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)
			jid, err := a.WA().JoinGroupWithLink(ctx, code)
			if err != nil {
				return err
			}
			refreshGroupAfterChange(ctx, a, jid)
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{"jid": jid.String(), "joined": true})
			}
			fmt.Fprintf(os.Stdout, "Joined: %s\n", jid.String())
			return nil
		},
	}
	cmd.Flags().StringVar(&code, "code", "", "invite code (from link)")
	return cmd
}
