package tools

import (
	"context"
	"fmt"
	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"strings"

	"github.com/igorski89/sgnl-mcp/internal/admin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- my_sessions / logout_everywhere: the person's own login account.

func (t *Tools) mySessions(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, admin.MySessions, error) {
	out, err := t.Self.Sessions(ctx)
	return nil, out, err
}

type LogoutOut struct {
	Done string `json:"done"`
	Note string `json:"note"`
}

func (t *Tools) logoutEverywhere(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, LogoutOut, error) {
	me, err := t.Self.Username(ctx)
	if err != nil {
		return nil, LogoutOut{}, err
	}
	still := ""
	if w := t.Self.StillWorking(true); w != "" {
		still = "Still working afterwards: " + w
	}
	q := confirm.Q(fmt.Sprintf("Log %s out EVERYWHERE now?", me),
		"Every SGNL login session and token of yours ends: browsers, phone and desktop apps that log in with SGNL, and this AI app too (you'll log in again here)",
		still, "Do this after losing a device, or if you think someone else is logged in as you")
	res, ok, err := t.confirm(ctx, req, q, me)
	if err != nil || res != nil {
		return res, LogoutOut{}, err
	}
	if !ok {
		return nil, LogoutOut{}, fmt.Errorf("the person declined: no one was logged out")
	}
	if err := t.Self.LogoutEverywhere(ctx); err != nil {
		return nil, LogoutOut{}, err
	}
	return nil, LogoutOut{Done: "logged out everywhere",
		Note: "Every SGNL login session and token ended, this connection's too: the next request here asks the person to log in again." +
			keep(t.Self.StillWorking(false), " still work: if a device with one is lost, ask whoever runs the instance to remove them.")}, nil
}

// keep: " <What><tail>" (a sentence), or "" when nothing outlives a logout.
func keep(what, tail string) string {
	if what == "" {
		return ""
	}
	return " " + strings.ToUpper(what[:1]) + what[1:] + tail
}
