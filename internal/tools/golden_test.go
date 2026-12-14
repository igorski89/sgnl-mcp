package tools

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/admin"
	"github.com/igorski89/sgnl-mcp/internal/jmap"
	"github.com/igorski89/sgnl-mcp/internal/listmonk"
	"github.com/igorski89/sgnl-mcp/internal/opencloud"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolsJSON: every tool as clients see it (name, description,
// annotations, input schema), in order.
func toolsJSON(t *testing.T, s *mcp.Server) []byte {
	t.Helper()
	r, err := connect(t, s).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.MarshalIndent(r.Tools, "", " ")
	return append(b, '\n')
}

// golden: compares with testdata/<name>; SGNL_GOLDEN=1 writes it.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := "testdata/" + name
	if os.Getenv("SGNL_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s changed (SGNL_GOLDEN=1 rewrites it after a deliberate change)", path)
	}
}

// With every app configured (as on prod), the tools people see are
// exactly as recorded: name, description, annotations and arguments.
func TestUserToolsWithEverythingUnchanged(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "u"}, nil)
	(&Tools{Auth: fakeTokens{}, JMAP: jmap.New("http://x/session"), Files: opencloud.New("http://x"), News: listmonk.New("http://x"), Access: Access{All: true},
		Self: admin.SelfForTest(&admin.Client{}, &admin.Client{}, nil)}).Register(s)
	golden(t, "user_tools_all.json", toolsJSON(t, s))
}
