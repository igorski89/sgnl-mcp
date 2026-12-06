package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/confirm"
)

// fakeAccounts: Forgejo's admin users and OpenCloud's users, each with a
// record of the changes.
type fakeAccounts struct {
	mu       sync.Mutex
	fj       map[string]map[string]any // login → user
	oc       map[string]map[string]any // id → user
	fjPatch  []map[string]any
	ocPatch  []string
	fjBroken bool
	ocIgnore bool // answer PATCH ok but change nothing
}

func newFakeAccounts(t *testing.T) (*fakeAccounts, *Forgejo, *Files) {
	f := &fakeAccounts{
		fj: map[string]map[string]any{
			"hugo": {"login": "hugo", "login_name": "hugo", "source_id": float64(2), "prohibit_login": false},
			"boss": {"login": "boss", "login_name": "boss", "source_id": float64(2), "prohibit_login": false, "is_admin": true},
		},
		oc: map[string]map[string]any{
			"uh": {"id": "uh", "onPremisesSamAccountName": "hugo", "accountEnabled": true},
			"ub": {"id": "ub", "onPremisesSamAccountName": "boss"},
		},
	}
	fj := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "token fjtok" || f.fjBroken {
			w.WriteHeader(401)
			w.Write([]byte(`{"message":"token is required"}`))
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/admin/users":
			var l []any
			if r.URL.Query().Get("page") == "1" {
				for _, u := range f.fj {
					l = append(l, u)
				}
			}
			json.NewEncoder(w).Encode(l)
		case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/"):
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			f.fjPatch = append(f.fjPatch, b)
			f.fj[strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/")]["prohibit_login"] = b["prohibit_login"]
			w.Write([]byte(`{}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(fj.Close)
	oc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer admintok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/graph/v1.0/users":
			var l []any
			for _, u := range f.oc {
				l = append(l, u)
			}
			json.NewEncoder(w).Encode(map[string]any{"value": l})
		case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/graph/v1.0/users/"):
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			id := strings.TrimPrefix(r.URL.Path, "/graph/v1.0/users/")
			bb, _ := json.Marshal(b)
			f.ocPatch = append(f.ocPatch, id+" "+string(bb))
			if !f.ocIgnore {
				f.oc[id]["accountEnabled"] = b["accountEnabled"]
			}
			w.Write([]byte(`{}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(oc.Close)
	return f, &Forgejo{Base: fj.URL, Token: "fjtok", HTTP: fj.Client()},
		&Files{Base: oc.URL, Token: func(context.Context) (string, error) { return "admintok", nil }, HTTP: oc.Client()}
}

func suspendTools(t *testing.T) (*Tools, *fakeLogin, *fakeMailW, *fakeAccounts) {
	fl, read, write := newFake(t)
	fm, mw := newFakeMailW(t)
	fm.accts["u2"]["permissions"] = map[string]any{"@type": "Inherit"}
	fm.accts["u2"]["roles"] = map[string]any{"@type": "User"}
	fa, fj, drive := newFakeAccounts(t)
	at := writeTools(read, write)
	at.MailWrite, at.Forgejo, at.Drive = mw, fj, drive
	return at, fl, fm, fa
}

// Suspend reads each system, asks with the typed username, and blocks all
// four; resume gives all four back. The mail server gets exactly the two
// permission shapes its fork exempts.
func TestSuspendAndResume(t *testing.T) {
	at, fl, fm, fa := suspendTools(t)
	cs, asked := wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if isErr {
		t.Fatal(txt)
	}
	q := (*asked)[0].Message
	for _, want := range []string{"SUSPEND hugo everywhere", "Login server: enabled → disabled", "Mail: logins allowed → logins blocked",
		"Forgejo: login allowed → login prohibited", "Files: account enabled → account disabled", "Type their username, hugo"} {
		if !strings.Contains(q, want) {
			t.Errorf("question lacks %q: %s", want, q)
		}
	}
	if !fl.users["hugo"].Disabled {
		t.Error("login not disabled")
	}
	if got := fm.get("u2", "permissions"); got != `{"@type":"Merge","disabledPermissions":{"authenticate":true},"enabledPermissions":{}}` {
		t.Errorf("mail: %s", got)
	}
	if want := `{"update":{"u2":{"permissions":{"@type":"Merge","disabledPermissions":{"authenticate":true},"enabledPermissions":{}}}}}`; !strings.Contains(fm.sets[0], want[1:len(want)-1]) {
		t.Errorf("mail set: %s", fm.sets[0])
	}
	if len(fa.fjPatch) != 1 || fa.fjPatch[0]["prohibit_login"] != true || fa.fjPatch[0]["login_name"] != "hugo" || fa.fjPatch[0]["source_id"] != float64(2) {
		t.Errorf("forgejo: %v", fa.fjPatch)
	}
	if len(fa.ocPatch) != 1 || fa.ocPatch[0] != `uh {"accountEnabled":false}` {
		t.Errorf("files: %v", fa.ocPatch)
	}
	if !strings.Contains(txt, `"failed":0`) || strings.Count(txt, "✓") != 4 {
		t.Errorf("result: %s", txt)
	}

	// Again: nothing to change, no question.
	n := len(*asked)
	if txt, _ := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"}); !strings.Contains(txt, "nothing to change") || len(*asked) != n {
		t.Errorf("again: %s", txt)
	}

	cs, asked = wsession(t, at, yes)
	txt, isErr = call(t, cs, "admin_resume", map[string]any{"username": "hugo"})
	if isErr || !strings.Contains((*asked)[0].Message, "by admin_suspend or set by hand") {
		t.Fatalf("resume: %s %v", txt, *asked)
	}
	if fl.users["hugo"].Disabled || fm.get("u2", "permissions") != `{"@type":"Inherit"}` || fa.fj["hugo"]["prohibit_login"] != false || fa.oc["uh"]["accountEnabled"] != true {
		t.Errorf("not resumed: %v %s %v %v", fl.users["hugo"].Disabled, fm.get("u2", "permissions"), fa.fj["hugo"], fa.oc["uh"])
	}
}

// An administrator's mail account is left alone (the mail server's fork
// only exempts plain users); the other three still happen.
func TestSuspendAdminMailAccount(t *testing.T) {
	at, fl, fm, _ := suspendTools(t)
	fm.accts["u2"]["roles"] = map[string]any{"@type": "Admin"}
	cs, asked := wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if isErr || !strings.Contains((*asked)[0].Message, "administrator account, can't be suspended from here (needs full rights)") {
		t.Fatalf("%s", txt)
	}
	if fm.setCount() != 0 || !fl.users["hugo"].Disabled || !strings.Contains(txt, `"failed":1`) || !strings.Contains(txt, "✗ Mail: not changed") {
		t.Errorf("sets %d: %s", fm.setCount(), txt)
	}
}

// What can't be reached is reported, the rest done.
func TestSuspendPartial(t *testing.T) {
	at, fl, _, fa := suspendTools(t)
	at.Drive = nil
	fa.fjBroken = true
	cs, _ := wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if isErr || !fl.users["hugo"].Disabled || !strings.Contains(txt, `"failed":2`) ||
		!strings.Contains(txt, "Forgejo answered 401") || !strings.Contains(txt, "no file-app access") || !strings.Contains(txt, "except 2 system(s)") {
		t.Errorf("%s", txt)
	}
}

func TestSuspendGuards(t *testing.T) {
	at, fl, fm, _ := suspendTools(t)
	at.FirstAdmin = "hugo"
	cs, asked := wsession(t, at, typed("boss"))
	if txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "boss"}); !isErr || !strings.Contains(txt, "yourself") {
		t.Errorf("self: %s", txt)
	}
	if txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"}); !isErr || !strings.Contains(txt, "first admin") {
		t.Errorf("first admin: %s", txt)
	}
	at.FirstAdmin = ""
	cs, _ = wsession(t, at, typed("hug"))
	if txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"}); !isErr || fl.users["hugo"].Disabled || fm.setCount() != 0 {
		t.Errorf("mistyped: %s", txt)
	}
	if len(*asked) != 0 {
		t.Error("asked though refused")
	}
	// The write key's guard: permissions only alone and only the two shapes.
	for _, p := range []map[string]any{
		{"permissions": map[string]any{"@type": "Merge", "enabledPermissions": map[string]any{}, "disabledPermissions": map[string]any{"authenticate": true, "jmap": true}}},
		{"permissions": map[string]any{"@type": "Merge", "enabledPermissions": map[string]any{"impersonate": true}, "disabledPermissions": map[string]any{"authenticate": true}}},
		{"permissions": permsActive, "quotas": map[string]any{"maxDiskQuota": 1}},
		{"permissions": map[string]any{"@type": "Replace"}},
		{"permissions/disabledPermissions/authenticate": true},
	} {
		if checkSet(mcall{"x:Account/set", map[string]any{"update": map[string]any{"u2": p}}}) == nil {
			t.Errorf("allowed: %v", p)
		}
	}
	for _, p := range []map[string]any{permsActive, permsSuspended} {
		if err := checkSet(mcall{"x:Account/set", map[string]any{"update": map[string]any{"u2": map[string]any{"permissions": p}}}}); err != nil {
			t.Errorf("refused %v: %v", p, err)
		}
	}
}

// Forgejo's key only lists accounts and switches prohibit_login.
func TestForgejoGuard(t *testing.T) {
	for _, c := range []struct {
		m, p string
		b    map[string]any
	}{
		{"PATCH", "/api/v1/admin/users/hugo", map[string]any{"login_name": "hugo", "source_id": 2, "prohibit_login": true, "admin": true}},
		{"PATCH", "/api/v1/admin/users/hugo", map[string]any{"login_name": "hugo", "source_id": 2, "prohibit_login": "yes"}},
		{"PATCH", "/api/v1/admin/users/hugo", map[string]any{"password": "x"}},
		{"POST", "/api/v1/admin/users", map[string]any{}},
		{"DELETE", "/api/v1/admin/users/hugo", nil},
		{"POST", "/api/v1/admin/users/hugo/keys", map[string]any{}},
		{"GET", "/api/v1/repos/search", nil},
	} {
		if forgejoAllowed(c.m, c.p, c.b) == nil {
			t.Errorf("%s %s %v allowed", c.m, c.p, c.b)
		}
	}
	if filesAllowed("PATCH", "/graph/v1.0/users/uh", map[string]any{"accountEnabled": false, "displayName": "x"}) == nil ||
		filesAllowed("PATCH", "/graph/v1.0/users/uh", map[string]any{"mail": "x@y"}) == nil {
		t.Error("file-app account changed beyond accountEnabled")
	}
}

// Offboarding reads Forgejo when it has the key, and points at admin_suspend.
func TestOffboardingForgejo(t *testing.T) {
	_, read, write := newFake(t)
	_, fj, _ := newFakeAccounts(t)
	at := &Tools{API: read, Write: write, Ask: &confirm.Asker{}, Forgejo: fj}
	out, _ := offboard(t, at, "boss")
	if c := section(t, out, "Forgejo"); c.State != stFound || !strings.Contains(c.Line, "login allowed") || !strings.Contains(c.Line, "site admin") {
		t.Errorf("forgejo: %+v", c)
	}
	if c := section(t, out, "Mail: mailbox"); !strings.Contains(c.Line, "to block what's open: admin_suspend boss") {
		t.Errorf("hint: %s", c.Line)
	}
}

// A refused mail update, a mail state the server didn't give, and a
// change that doesn't read back as wanted are each a ✗, never a ✓.
func TestSuspendOnlyWhatReadsBack(t *testing.T) {
	at, fl, fm, fa := suspendTools(t)
	fm.refuse = true
	fa.ocIgnore = true
	cs, _ := wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if isErr || !fl.users["hugo"].Disabled {
		t.Fatal(txt)
	}
	for _, want := range []string{"✗ Mail: failed", "✗ Files: sent, but it reads back as account enabled", "✓ Forgejo", "✓ Login server", `"failed":2`} {
		if !strings.Contains(txt, want) {
			t.Errorf("lacks %q: %s", want, txt)
		}
	}

	at, _, fm, _ = suspendTools(t)
	delete(fm.accts["u2"], "permissions")
	cs, asked := wsession(t, at, typed("hugo"))
	txt, _ = call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if fm.setCount() != 0 || !strings.Contains((*asked)[0].Message, "the mail server didn't say") || !strings.Contains(txt, "✗ Mail: not changed") {
		t.Errorf("unknown mail state: %d sets, %s", fm.setCount(), txt)
	}
}
