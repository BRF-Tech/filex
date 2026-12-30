package cliclient

import (
	"context"
	"strconv"
	"strings"
)

// Account is who the token is for (GET /api/auth/me): the account's id on the
// server, and what a person calls it.
func (c *Client) Account(ctx context.Context) (id, name string, err error) {
	var me struct {
		User *struct {
			ID          int64  `json:"id"`
			DisplayName string `json:"display_name"`
			Username    string `json:"username"`
			Email       string `json:"email"`
		} `json:"user"`
	}
	if _, err := c.getJSONInto(ctx, "/api/auth/me", nil, "account", &me); err != nil || me.User == nil {
		return "", "", err
	}
	for _, s := range []string{me.User.Email, me.User.Username, me.User.DisplayName} {
		if name = strings.TrimSpace(s); name != "" {
			break
		}
	}
	return strconv.FormatInt(me.User.ID, 10), name, nil
}
