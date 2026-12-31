package main

import (
	"github.com/openclaw/wacli/internal/app"
	"github.com/spf13/cobra"
)

func newGroupsCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "groups",
		Short: "Group management",
	}
	cmd.AddCommand(newGroupsCreateCmd(flags))
	cmd.AddCommand(newGroupsListCmd(flags))
	cmd.AddCommand(newGroupsRefreshCmd(flags))
	cmd.AddCommand(newGroupsInfoCmd(flags))
	cmd.AddCommand(newGroupsEventsCmd(flags))
	cmd.AddCommand(newGroupsRenameCmd(flags))
	cmd.AddCommand(newGroupsTopicCmd(flags, "topic"))
	cmd.AddCommand(newGroupsTopicCmd(flags, "description"))
	cmd.AddCommand(newGroupsToggleCmd(flags, "announce-only", "Set whether only admins can send messages", "announce_only", app.WAClient.SetGroupAnnounce))
	cmd.AddCommand(newGroupsToggleCmd(flags, "locked", "Set whether only admins can edit group info", "locked", app.WAClient.SetGroupLocked))
	cmd.AddCommand(newGroupsToggleCmd(flags, "join-approval", "Set whether new members need an admin's approval to join", "join_approval", app.WAClient.SetGroupJoinApproval))
	cmd.AddCommand(newGroupsToggleCmd(flags, "admin-add", "Set whether only admins can add members (--off lets every member add)", "admin_add", app.WAClient.SetGroupAdminAdd))
	cmd.AddCommand(newGroupsPhotoCmd(flags))
	cmd.AddCommand(newGroupsCommunityCmd(flags))
	cmd.AddCommand(newGroupsParticipantsCmd(flags))
	cmd.AddCommand(newGroupsRequestsCmd(flags))
	cmd.AddCommand(newGroupsInviteCmd(flags))
	cmd.AddCommand(newGroupsJoinCmd(flags))
	cmd.AddCommand(newGroupsLeaveCmd(flags))
	cmd.AddCommand(newGroupsPruneCmd(flags))
	return cmd
}
