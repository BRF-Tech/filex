package cliclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// OwnFolders is what the server tells about the accounts' own folders (task
// #400): the caller's own as a wire path (capabilities home_folder, "" when
// none), the caller's label (GET /api/auth/me: display name, else username,
// else address - model.PersonLabel), and the other accounts' own folders the
// caller can see, wire path -> owner's label (capabilities home_folders). A
// server older than #400 tells none of it: "", "", nil and no error. The
// sync engine names these folders on this computer by it (internal/homename,
// GitHub #163).
func (c *Client) OwnFolders(ctx context.Context) (own, ownLabel string, others map[string]string, err error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/capabilities", nil, nil)
	if err != nil {
		return "", "", nil, err
	}
	raw, err := c.doJSON(req)
	if err != nil {
		return "", "", nil, err
	}
	var caps struct {
		Own    any `json:"home_folder"`
		Others any `json:"home_folders"`
	}
	if err := json.Unmarshal(raw, &caps); err != nil {
		return "", "", nil, fmt.Errorf("parse capabilities: %w", err)
	}
	if s, ok := caps.Own.(string); ok && strings.Contains(s, "://") {
		own = s
	}
	if m, ok := caps.Others.(map[string]any); ok {
		for w, v := range m {
			if s, ok := v.(string); ok && strings.Contains(w, "://") && strings.TrimSpace(s) != "" {
				if others == nil {
					others = map[string]string{}
				}
				others[w] = s
			}
		}
	}
	if own == "" {
		return "", "", others, nil
	}
	var me struct {
		User *struct {
			DisplayName string `json:"display_name"`
			Username    string `json:"username"`
			Email       string `json:"email"`
		} `json:"user"`
	}
	if _, err := c.getJSONInto(ctx, "/api/auth/me", nil, "account", &me); err != nil {
		return "", "", nil, err
	}
	if me.User != nil {
		for _, s := range []string{me.User.DisplayName, me.User.Username, me.User.Email} {
			if v := strings.TrimSpace(s); v != "" {
				ownLabel = v
				break
			}
		}
	}
	return own, ownLabel, others, nil
}
