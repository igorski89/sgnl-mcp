package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/admin"
	"github.com/igorski89/sgnl-mcp/internal/listmonk"
	"github.com/igorski89/sgnl-mcp/internal/opencloud"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Without a mail server (SGNL_MCP_JMAP_URL unset: the company's mail is
// elsewhere) nothing on it is offered, everything else is, and no tool
// reaches for the mail server anyway (every one is called once).
func TestNoMailServerNoMailTools(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer down.Close()
	ac := &admin.Client{Base: down.URL, TokenURL: down.URL + "/token", ID: "c", Secret: "s", HTTP: down.Client()}
	mk := func() *mcp.ClientSession {
		s := mcp.NewServer(&mcp.Implementation{Name: "u"}, nil)
		(&Tools{Auth: fakeTokens{}, Files: opencloud.New(down.URL), News: listmonk.New(down.URL), Access: Access{All: true},
			Self: admin.SelfForTest(ac, ac, nil), Experiments: map[string]bool{"audcheck": true}}).Register(s)
		return connect(t, s)
	}
	r, err := mk().ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tool := range r.Tools {
		got[tool.Name] = true
		for _, p := range []string{"mail_", "mailbox_", "identity_", "event_", "calendar_", "contact_", "availability_", "out_of_office_", "day_overview"} {
			if strings.HasPrefix(tool.Name, p) {
				t.Errorf("%s offered without a mail server", tool.Name)
			}
		}
	}
	for _, want := range []string{"whoami", "my_sessions", "logout_everywhere", "file_read", "file_save", "folder_list", "newsletter_lists", "aud_check"} {
		if !got[want] {
			t.Errorf("%s missing without a mail server", want)
		}
	}
	for _, tool := range r.Tools {
		cs := mk()
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool.Name, Arguments: argsFor(tool.InputSchema)}); err != nil {
			t.Errorf("%s: %v", tool.Name, err)
		}
	}
}

// logout_everywhere names only the credentials of apps the instance runs.
func TestLogoutEverywhereWithoutMail(t *testing.T) {
	ac := &admin.Client{Base: "http://x", TokenURL: "http://x/token", ID: "c", Secret: "s"}
	self := admin.SelfForTest(ac, ac, nil)
	self.Absent = map[string]string{admin.AppMail: admin.NoApp(admin.AppMail), admin.AppForgejo: admin.NoApp(admin.AppForgejo)}
	s := mcp.NewServer(&mcp.Implementation{Name: "u"}, nil)
	(&Tools{Auth: fakeTokens{}, Access: Access{All: true}, Self: self}).Register(s)
	r, err := connect(t, s).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range r.Tools {
		if tool.Name != "logout_everywhere" {
			continue
		}
		if want := "(you log in again). The file app's app tokens keep working."; !strings.Contains(tool.Description, want) {
			t.Errorf("%q lacks %q", tool.Description, want)
		}
		return
	}
	t.Error("no logout_everywhere")
}
