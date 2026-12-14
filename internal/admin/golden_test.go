package admin

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"github.com/igorski89/sgnl-mcp/internal/listmonk"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func toolsJSON(t *testing.T, at *Tools) []byte {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "a"}, nil)
	at.Register(s)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := s.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	r, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.MarshalIndent(r.Tools, "", " ")
	return append(b, '\n')
}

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

// allApps: an admin endpoint with every app configured, as on prod.
func allApps() *Tools {
	return &Tools{API: &Client{}, Write: &Client{}, Ask: &confirm.Asker{}, UserDomain: "co.example",
		Grafana: &Grafana{}, Mail: &Stalwart{}, MailWrite: &Stalwart{Write: true}, MailGroupCreate: true,
		Files: &Files{}, Drive: &Files{}, CertHosts: []string{"x.example"}, News: listmonk.New("http://x"),
		Vault: &Vault{}, Forgejo: &Forgejo{}, Audit: nil}
}

func TestAdminToolsWithEverythingUnchanged(t *testing.T) {
	golden(t, "admin_tools_all.json", toolsJSON(t, allApps()))
}
