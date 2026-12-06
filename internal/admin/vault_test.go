package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeVault struct {
	mu      sync.Mutex
	imports []vaultImport
	badKey  bool
	tokens  int
	stale   bool // the next import's token is refused once (a rotated key)
}

func (f *fakeVault) serve(t *testing.T) *Vault {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/identity/connect/token":
			r.ParseForm()
			if f.badKey || r.Form.Get("client_id") != "organization.o1" || r.Form.Get("client_secret") != "sec" ||
				r.Form.Get("scope") != "api.organization" || r.Form.Get("grant_type") != "client_credentials" {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"invalid_client"}`))
				return
			}
			f.tokens++
			w.Write([]byte(`{"access_token":"vtok","expires_in":3600}`))
		case "/api/public/organization/import":
			if f.stale {
				f.stale = false
				w.WriteHeader(401)
				return
			}
			if r.Header.Get("Authorization") != "Bearer vtok" || r.Method != "POST" {
				w.WriteHeader(401)
				return
			}
			var b vaultImport
			json.NewDecoder(r.Body).Decode(&b)
			f.imports = append(f.imports, b)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return &Vault{Base: srv.URL, ClientID: "organization.o1", Secret: "sec", Groups: map[string]string{"everyone": "sgnl_users", "admins": "admins"},
		HTTP: srv.Client(), Now: time.Now}
}

func vaultTools(t *testing.T) (*Tools, *fakeLogin, *fakeVault) {
	fl, read, write := newFake(t)
	fv := &fakeVault{}
	at := writeTools(read, write)
	at.Vault = fv.serve(t)
	return at, fl, fv
}

// The dry run shows what would be sent and sends nothing; apply needs the
// typed group name (people not listed are removed), then sets the
// organisation exactly: members by email (disabled ones revoked), the
// managed groups with their externalId prefix, excluded accounts left out.
func TestVaultSyncApply(t *testing.T) {
	at, fl, fv := vaultTools(t)
	fl.users["hugo"].Disabled = true
	fl.users["bot"] = &apiUser{Username: "bot", Email: "bot@co.example", Groups: []string{"sgnl_users"}}
	at.Vault.Exclude = []string{"bot"}
	cs, _ := wsession(t, at, yes)
	txt, isErr := call(t, cs, "admin_sync", map[string]any{"app": "vault"})
	if isErr || len(fv.imports) != 0 || !strings.Contains(txt, "members (invited by email if new): boss") ||
		!strings.Contains(txt, "group admins (from admins): boss") || !strings.Contains(txt, "revoked (login disabled): hugo") || strings.Contains(txt, "bot") {
		t.Fatalf("dry run: %s", txt)
	}
	cs, _ = wsession(t, at, func(*mcp.ElicitRequest) *mcp.ElicitResult {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"group": "yes"}}
	})
	if txt, isErr := call(t, cs, "admin_sync", map[string]any{"app": "vault", "apply": true}); !isErr || len(fv.imports) != 0 {
		t.Fatalf("mistyped: %s", txt)
	}
	cs, asked := wsession(t, at, func(*mcp.ElicitRequest) *mcp.ElicitResult {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"group": "sgnl_users"}}
	})
	txt, isErr = call(t, cs, "admin_sync", map[string]any{"app": "vault", "apply": true})
	if isErr || len(fv.imports) != 1 || !strings.Contains((*asked)[0].Message, "synced members not listed are REMOVED (people invited by hand and owners stay)") {
		t.Fatalf("apply: %s", txt)
	}
	b, _ := json.Marshal(fv.imports[0])
	want := `{"members":[{"email":"boss@co.example","externalId":"boss","deleted":false},{"email":"hugo@co.example","externalId":"hugo","deleted":true}],` +
		`"groups":[{"name":"admins","externalId":"keycloak:admins","memberExternalIds":["boss"]},{"name":"everyone","externalId":"keycloak:sgnl_users","memberExternalIds":["boss"]}],"overwriteExisting":true}`
	if string(b) != want {
		t.Errorf("import:\n%s\nwant\n%s", b, want)
	}
	if !strings.Contains(txt, "an owner still confirms") && !strings.Contains(txt, "An owner still confirms") {
		t.Errorf("owner's part not said: %s", txt)
	}
}

// After a change the import runs without overwriteExisting: nobody removed.
func TestVaultAutoSyncNeverRemoves(t *testing.T) {
	at, _, fv := vaultTools(t)
	cs, _ := wsession(t, at, yes)
	txt, isErr := call(t, cs, "admin_group_add", map[string]any{"username": "hugo", "groups": []string{"admins"}})
	if isErr || len(fv.imports) != 1 || fv.imports[0].OverwriteExisting || !strings.Contains(txt, "password manager: members and groups sent (2 people; nobody removed") {
		t.Fatalf("%s %+v", txt, fv.imports)
	}
	if g := fv.imports[0].Groups[0]; g.Name != "admins" || strings.Join(g.MemberExternalIDs, ",") != "boss,hugo" {
		t.Errorf("admins group: %+v", g)
	}
}

// A login group the config names that doesn't exist, or a refused key:
// nothing is sent, the admin's change still stands.
func TestVaultSyncRefusals(t *testing.T) {
	at, fl, fv := vaultTools(t)
	at.Vault.Groups["dev"] = "no-such-group"
	cs, _ := wsession(t, at, yes)
	if txt, isErr := call(t, cs, "admin_sync", map[string]any{"app": "vault"}); !isErr || !strings.Contains(txt, `no group "no-such-group"`) {
		t.Errorf("missing group: %s", txt)
	}
	delete(at.Vault.Groups, "dev")
	fv.badKey = true
	cs, _ = wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_disable", map[string]any{"username": "hugo"})
	if isErr || !fl.users["hugo"].Disabled || !strings.Contains(txt, "password manager: not synced (the password manager refused the organisation key: 400") || len(fv.imports) != 0 {
		t.Errorf("bad key: %s", txt)
	}
}

// A token refused once (the key was rotated) is fetched again; the dry run
// says whether the key is accepted.
func TestVaultTokenRetryAndCheck(t *testing.T) {
	at, _, fv := vaultTools(t)
	cs, _ := wsession(t, at, yes)
	if txt, _ := call(t, cs, "admin_sync", map[string]any{"app": "vault"}); !strings.Contains(txt, "the organisation key is accepted") {
		t.Errorf("dry run: %s", txt)
	}
	fv.stale = true
	if txt, isErr := call(t, cs, "admin_group_add", map[string]any{"username": "hugo", "groups": []string{"admins"}}); isErr || len(fv.imports) != 1 || fv.tokens != 2 {
		t.Errorf("retry: %s, %d imports, %d tokens", txt, len(fv.imports), fv.tokens)
	}
	fv.badKey = true
	at.Vault.tok = ""
	if txt, _ := call(t, cs, "admin_sync", map[string]any{"app": "vault"}); !strings.Contains(txt, "THE ORGANISATION KEY ISN'T ACCEPTED") {
		t.Errorf("bad key dry run: %s", txt)
	}
}

// Both apps in one admin_sync: one dialog with both parts and the typed
// group name; a newsletter failure doesn't stop the vault.
func TestSyncBothApps(t *testing.T) {
	at, _, fv := vaultTools(t)
	fn := &fakeNews{users: []map[string]any{lmUser(1, "boss", "boss@co.example", "enabled")}}
	at.News = fn.serve(t)
	at.NewsToken = func(context.Context) (string, error) { return "admintok", nil }
	cs, asked := wsession(t, at, func(*mcp.ElicitRequest) *mcp.ElicitResult {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"group": "sgnl_users"}}
	})
	fn.mu.Lock()
	fn.failPost = true
	fn.mu.Unlock()
	txt, isErr := call(t, cs, "admin_sync", map[string]any{"apply": true})
	q := (*asked)[0].Message
	if isErr || !strings.Contains(q, "Newsletter (listmonk): change 1 account(s)") || !strings.Contains(q, "Password manager: set the synced members") || !strings.Contains(q, "type sgnl_users") {
		t.Fatalf("%s\n%s", txt, q)
	}
	if len(fv.imports) != 1 || !fv.imports[0].OverwriteExisting || !strings.Contains(txt, "create hugo") || !strings.Contains(txt, "password manager: organisation set") {
		t.Errorf("%s", txt)
	}
}
