package handlers

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The MCP tools of the bell, stars, comments and item permissions
// (ai_doors_people.go), registered with the other door tools
// (registerDoorTools) and gated by fileToolVerb like every file tool.

type mcpNotificationsListIn struct {
	Unread bool `json:"unread,omitempty" jsonschema:"only the ones not read yet (default false)"`
	Limit  int  `json:"limit,omitempty" jsonschema:"notices per page: default 50, 1 to 500 (anything else = 50)"`
	Offset int  `json:"offset,omitempty" jsonschema:"notices to skip, default 0"`
}

type mcpNotificationReadIn struct {
	ID  int64 `json:"id,omitempty" jsonschema:"the notice to mark read: id in notifications_list"`
	All bool  `json:"all,omitempty" jsonschema:"mark every notice you can see read; id is then ignored (default false)"`
}

type mcpStarIn struct {
	Path string `json:"path" jsonschema:"the file or folder, as adapter://folder/name (main://reports/q1.pdf)"`
	Star *bool  `json:"star,omitempty" jsonschema:"true (default) stars it, false takes the star off"`
}

type mcpCommentAddIn struct {
	Path string `json:"path" jsonschema:"the file or folder, as adapter://folder/name (main://reports/q1.pdf)"`
	Text string `json:"text" jsonschema:"the comment, plain text, 1 to 5000 characters"`
}

type mcpCommentIDIn struct {
	ID int64 `json:"id" jsonschema:"id in file_comments"`
}

type mcpPermissionUsersIn struct {
	Q string `json:"q" jsonschema:"any part of a name, username or e-mail address (ali, or @example.com); empty = the first 10 people"`
}

type mcpPermissionSetIn struct {
	Path    string `json:"path" jsonschema:"the file or folder, as adapter://folder/name (main://reports)"`
	UserID  int64  `json:"user_id,omitempty" jsonschema:"the person: id in file_permission_users. Give this or group_id, not both"`
	GroupID int64  `json:"group_id,omitempty" jsonschema:"the group, whose every member gets the level. Give this or user_id, not both"`
	Level   string `json:"level" jsonschema:"viewer (see), editor (change too) or owner (manage access too)"`
}

type mcpPermissionRevokeIn struct {
	ID    int64 `json:"id" jsonschema:"id of a row in file_permissions"`
	Group bool  `json:"group,omitempty" jsonschema:"true when that row's kind is group (default false = a person's grant)"`
}

func registerPeopleTools(srv *mcp.Server, ops *aiOps) {
	regDoorTool(srv, ops, "notifications_list",
		"List your notifications (the bell), newest first: {items: [{id, event, title, body, read_at, …}], total, limit, offset} - yours and the broadcasts you may see. Listing does not mark them read; notification_read does. A key confined to a folder sees only the notices about files inside it, and the ones that name no file.",
		func(ctx context.Context, in mcpNotificationsListIn) (doorAnswer, error) {
			return ops.NotificationsList(ctx, in.Unread, in.Limit, in.Offset)
		}, nil)

	regDoorTool(srv, ops, "notification_read",
		"Mark one notification read (id), or every one you can see (all: true, which wins when both are given; neither is an error). Only your own bell changes, and there is no way back to unread here. Repeating it changes nothing, and an unknown id is not reported. Get ids from notifications_list.",
		func(ctx context.Context, in mcpNotificationReadIn) (doorAnswer, error) {
			return ops.NotificationRead(ctx, in.ID, in.All)
		}, nil)

	regDoorTool(srv, ops, "file_star",
		"Star a file or folder for yourself, or take the star off (star: false): a private bookmark that only you see, listed under Starred. Repeating it changes nothing; not for a storage's root. For named labels use file_tags.",
		func(ctx context.Context, in mcpStarIn) (doorAnswer, error) {
			star := in.Star == nil || *in.Star
			return ops.Star(ctx, in.Path, star)
		}, nil)

	regDoorTool(srv, ops, "file_comments",
		"List the comments on a file or folder, oldest first, no paging (an empty list when there are none): {comments: [{id, user_id, body, created_at, can_delete, …}], node_id}. Read-only; everyone who can see the item can read them. Add one with file_comment_add, delete one with file_comment_delete {id} where can_delete is true.",
		func(ctx context.Context, in mcpPathIn) (doorAnswer, error) { return ops.Comments(ctx, in.Path) }, nil)

	regDoorTool(srv, ops, "file_comment_add",
		"Add a comment to a file or folder. Everyone who can see the item can read it, and its owner is notified; every call adds another one. Needs the account's comments.write and the key's comments:rw. Read the thread with file_comments; there is no edit, only file_comment_delete.",
		func(ctx context.Context, in mcpCommentAddIn) (doorAnswer, error) {
			return ops.CommentAdd(ctx, in.Path, in.Text)
		}, nil)

	regDoorTool(srv, ops, "file_comment_delete",
		"Delete one comment by its id: your own or, for an administrator, any on the tenant's files. It cannot be brought back, and deleting it again is a not-found error. Needs the key's comments:rw. file_comments has the ids, and can_delete.",
		func(ctx context.Context, in mcpCommentIDIn) (doorAnswer, error) { return ops.CommentDelete(ctx, in.ID) },
		func(in mcpCommentIDIn) string { return fmt.Sprint(in.ID) })

	regDoorTool(srv, ops, "file_permissions",
		"List who has access to a file or folder, as its Share dialog shows the owner: {path, storage_rbac, direct: [grants on it], inherited: [grants from a folder above], effective (your own level)}. Each grant has an id, kind (user or group), the person or group and the level. Read-only; needs owner level on the item. Change it with file_permission_set and file_permission_revoke; public links are in share_list.",
		func(ctx context.Context, in mcpPathIn) (doorAnswer, error) { return ops.Permissions(ctx, in.Path) }, nil)

	regDoorTool(srv, ops, "file_permission_users",
		"Find a person's id for file_permission_set, by part of their name, username or e-mail address (upper and lower case are one): {users: [{id, email, display_name, username, role}]}. Read-only. At most 10 people of your tenant, no groups; an empty list when nobody matches. Give more of the name if the person is missing. Who already has access to an item is in file_permissions.",
		func(ctx context.Context, in mcpPermissionUsersIn) (doorAnswer, error) {
			return ops.PermissionUsers(ctx, in.Q)
		}, nil)

	regDoorTool(srv, ops, "file_permission_set",
		"Give a person (user_id) or a group (group_id), exactly one of them, a level on a file or folder; a folder's grant reaches everything inside it. A grant they already have on that path gets the new level, higher or lower. For somebody without an account use file_share. Needs owner level on the item, the account's share.users and a storage with access control (storage_rbac in file_permissions); a viewer account can only be given viewer. Undo it with file_permission_revoke.",
		func(ctx context.Context, in mcpPermissionSetIn) (doorAnswer, error) {
			return ops.PermissionSet(ctx, in.Path, in.UserID, in.GroupID, in.Level)
		}, nil)

	regDoorTool(srv, ops, "file_permission_revoke",
		"Take one grant away by its id (a row of file_permissions; group: true for a group's row, as the two are numbered apart). A grant inherited from a folder above, or through a group, still holds. An id that is not there is an error. Needs owner level on the item. To change the level use file_permission_set; to stop a public link, file_unshare.",
		func(ctx context.Context, in mcpPermissionRevokeIn) (doorAnswer, error) {
			return ops.PermissionRevoke(ctx, in.ID, in.Group)
		},
		func(in mcpPermissionRevokeIn) string { return fmt.Sprint(in.ID) })
}
