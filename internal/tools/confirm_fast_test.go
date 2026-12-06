package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// igor, 2026-12-06: no minimum answer time and no list of trusted apps.
// An app that can show the question may ask, and its answer counts
// however fast it comes back.
func TestInstantAnswerCounts(t *testing.T) {
	saved := confirm.Now
	t.Cleanup(func() { confirm.Now = saved })
	frozen := time.Now()
	confirm.Now = func() time.Time { return frozen }

	run := func(action string) *mcp.CallToolResult {
		s := mcp.NewServer(&mcp.Implementation{Name: "t"}, nil)
		(&Tools{Experiments: map[string]bool{"confirm": true}, Access: Access{All: true}}).Register(s)
		ct, st := mcp.NewInMemoryTransports()
		s.Connect(context.Background(), st, nil)
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: action}, nil
		}}).Connect(context.Background(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "confirm_test"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run("accept"); r.IsError || !strings.Contains(resultText(r), "accepted") {
		t.Fatalf("instant accept: %q", resultText(r))
	}
	if r := run("decline"); r.IsError || !strings.Contains(resultText(r), "declined") {
		t.Fatalf("instant decline: %q", resultText(r))
	}
}
