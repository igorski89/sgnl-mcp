package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/listmonk"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeNews: listmonk's users and roles, called as the admin ("admintok").
type fakeNews struct {
	mu    sync.Mutex
	users []map[string]any
	calls []string
	puts  []map[string]any
	// failPost: user creation fails (listmonk's own error)
	failPost bool
}

func (f *fakeNews) serve(t *testing.T) *listmonk.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer admintok" {
			w.WriteHeader(403)
			w.Write([]byte(`{"message":"unknown user"}`))
			return
		}
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/users":
			json.NewEncoder(w).Encode(map[string]any{"data": f.users})
		case r.Method == "GET" && r.URL.Path == "/api/roles/users":
			w.Write([]byte(`{"data":[{"id":1,"name":"Super Admin"},{"id":2,"name":"Editor"}]}`))
		case r.Method == "POST" && r.URL.Path == "/api/users" && f.failPost:
			w.WriteHeader(400)
			w.Write([]byte(`{"message":"username exists"}`))
		case r.Method == "POST" && r.URL.Path == "/api/users":
			body["id"] = float64(100 + len(f.users))
			f.users = append(f.users, body)
			json.NewEncoder(w).Encode(map[string]any{"data": body})
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/users/"):
			id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/users/"))
			f.puts = append(f.puts, body)
			for _, u := range f.users {
				if u["id"] == float64(id) {
					u["status"] = body["status"]
				}
			}
			w.Write([]byte(`{"data":{}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return listmonk.New(srv.URL)
}

func (f *fakeNews) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func lmUser(id int, name, email, status string) map[string]any {
	return map[string]any{"id": float64(id), "username": name, "email": email, "name": name, "type": "user", "status": status,
		"password_login": false, "user_role_id": 1, "user_role": map[string]any{"id": 1, "name": "Super Admin", "permissions": []string{}}, "list_role": nil}
}

func syncTools(t *testing.T, f *fakeNews) (*fakeLogin, *Tools) {
	fl, read, write := newFake(t)
	at := writeTools(read, write)
	at.News = f.serve(t)
	at.NewsToken = func(context.Context) (string, error) { return "admintok", nil }
	return fl, at
}

// A dry run lists the changes and changes nothing; apply asks with the
// list, then creates, follows the login's status and disables those no
// longer in sgnl_users. API users are never touched.
func TestSyncDryRunThenApply(t *testing.T) {
	f := &fakeNews{users: []map[string]any{
		lmUser(1, "boss", "Boss@co.example", "enabled"),
		lmUser(2, "gone", "gone@co.example", "enabled"),
		{"id": float64(3), "username": "api-bot", "email": nil, "type": "api", "status": "enabled", "user_role": map[string]any{"id": 1}},
	}}
	fl, at := syncTools(t, f)
	fl.users["hugo"].Disabled = true
	fl.users["ivy"] = &apiUser{Username: "ivy", Email: "ivy@co.example", DisplayName: "Ivy Lee", Groups: []string{"sgnl_users"}}
	cs, asked := wsession(t, at, yes)

	txt, isErr := call(t, cs, "admin_sync", nil)
	if isErr || !strings.Contains(txt, "Dry run") || len(f.changes()) != 0 || len(*asked) != 0 {
		t.Fatalf("dry run: %s, %v", txt, f.changes())
	}
	for _, want := range []string{"create hugo (hugo@co.example, Super Admin, disabled)", "create ivy (ivy@co.example, Super Admin)", "gone (gone@co.example): disabled (not in sgnl_users)"} {
		if !strings.Contains(txt, want) {
			t.Errorf("dry run lacks %q: %s", want, txt)
		}
	}
	if strings.Contains(txt, "api-bot") || strings.Contains(txt, "boss") {
		t.Errorf("touches an API user or an account in sync: %s", txt)
	}

	txt, isErr = call(t, cs, "admin_sync", map[string]any{"apply": true})
	if isErr || len(*asked) != 1 || !strings.Contains((*asked)[0].Message, "DISABLING 1 not in sgnl_users") || !strings.Contains((*asked)[0].Message, "create ivy (ivy@co.example, Super Admin)") {
		t.Fatalf("apply: %s, asked %v", txt, *asked)
	}
	if got := strings.Join(f.changes(), ","); got != "POST /api/users,POST /api/users,PUT /api/users/2" {
		t.Errorf("changes: %s", got)
	}
	ivy := f.users[len(f.users)-1]
	if ivy["username"] != "ivy" || ivy["name"] != "Ivy Lee" || ivy["password_login"] != false || ivy["user_role_id"] != float64(1) || ivy["status"] != "enabled" {
		t.Errorf("created: %v", ivy)
	}
	if p := f.puts[0]; p["status"] != "disabled" || p["user_role_id"] != float64(1) || p["password_login"] != false || p["email"] != "gone@co.example" {
		t.Errorf("status change: %v", p)
	}
	if txt, _ := call(t, cs, "admin_sync", nil); !strings.Contains(txt, "Nothing to change") {
		t.Errorf("after apply: %s", txt)
	}
}

func TestSyncDeclinedChangesNothing(t *testing.T) {
	f := &fakeNews{users: []map[string]any{lmUser(2, "gone", "gone@co.example", "enabled")}}
	_, at := syncTools(t, f)
	cs, _ := wsession(t, at, no)
	if txt, isErr := call(t, cs, "admin_sync", map[string]any{"apply": true}); !isErr || len(f.changes()) != 0 {
		t.Fatalf("declined: %s, %v", txt, f.changes())
	}
}

// After an admin's change the sync runs by itself: it adds and follows
// the login's status, never disables someone for leaving the group.
func TestAutoSyncAddsOnly(t *testing.T) {
	f := &fakeNews{users: []map[string]any{
		lmUser(1, "boss", "boss@co.example", "enabled"),
		lmUser(2, "gone", "gone@co.example", "enabled"),
	}}
	_, at := syncTools(t, f)
	cs, _ := wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_disable", map[string]any{"username": "hugo"})
	if isErr {
		t.Fatal(txt)
	}
	// hugo has no listmonk user yet: created, disabled as their login.
	if got := strings.Join(f.changes(), ","); got != "POST /api/users" || f.users[2]["status"] != "disabled" {
		t.Errorf("changes: %s %v", got, f.users)
	}
	if !strings.Contains(txt, "newsletter accounts: done: create hugo") || !strings.Contains(txt, "1 removal(s) left for admin_sync") {
		t.Errorf("result: %s", txt)
	}
}

// A short answer from the login server must not block everyone: the
// automatic run changes nothing, admin_sync only after the admin types the
// group's name (on a small instance, people leaving is a big share).
func TestSyncShrinkNeedsTypedGroup(t *testing.T) {
	var us []map[string]any
	for i := range 10 {
		us = append(us, lmUser(i+1, fmt.Sprint("p", i), fmt.Sprintf("p%d@co.example", i), "enabled"))
	}
	f := &fakeNews{users: us}
	_, at := syncTools(t, f)
	cs, _ := wsession(t, at, yes)
	if txt, isErr := call(t, cs, "admin_group_add", map[string]any{"username": "hugo", "groups": []string{"developers"}}); isErr ||
		!strings.Contains(txt, "newsletter accounts: not synced") || len(f.changes()) != 0 {
		t.Fatalf("auto: %s, %v", txt, f.changes())
	}
	if txt, _ := call(t, cs, "admin_sync", nil); !strings.Contains(txt, "CAREFUL: the login server lists 2 people in sgnl_users, the newsletter app has 10 enabled") {
		t.Errorf("dry run: %s", txt)
	}
	cs, _ = wsession(t, at, func(*mcp.ElicitRequest) *mcp.ElicitResult {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"group": "yes"}}
	})
	if txt, isErr := call(t, cs, "admin_sync", map[string]any{"apply": true}); !isErr || len(f.changes()) != 0 {
		t.Fatalf("mistyped: %s, %v", txt, f.changes())
	}
	cs, asked := wsession(t, at, func(*mcp.ElicitRequest) *mcp.ElicitResult {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"group": "sgnl_users"}}
	})
	if txt, isErr := call(t, cs, "admin_sync", map[string]any{"apply": true}); isErr || !strings.Contains((*asked)[0].Message, "type sgnl_users") {
		t.Fatalf("typed: %s", txt)
	}
	if n := len(f.changes()); n != 12 { // boss and hugo created, ten disabled
		t.Errorf("%d changes: %v", n, f.changes())
	}
}

// A user whose role listmonk didn't say isn't changed (a PUT without it
// could reset the role).
func TestSyncUnknownRoleNotChanged(t *testing.T) {
	u := lmUser(2, "gone", "gone@co.example", "enabled")
	delete(u, "user_role_id")
	u["user_role"] = nil
	f := &fakeNews{users: []map[string]any{lmUser(1, "boss", "boss@co.example", "enabled"), u}}
	_, at := syncTools(t, f)
	cs, _ := wsession(t, at, yes)
	txt, _ := call(t, cs, "admin_sync", map[string]any{"apply": true})
	if !strings.Contains(txt, "role isn't known") || slices.Contains(f.changes(), "PUT /api/users/2") {
		t.Errorf("%s %v", txt, f.changes())
	}
}

// Without a listmonk account of their own the admin is told, and the
// change to people still stands.
func TestSyncNoAccount(t *testing.T) {
	_, at := syncTools(t, &fakeNews{})
	at.NewsToken = func(context.Context) (string, error) { return "othertok", nil }
	cs, _ := wsession(t, at, yes)
	if txt, isErr := call(t, cs, "admin_sync", nil); !isErr || !strings.Contains(txt, "no newsletter (listmonk) account") {
		t.Errorf("sync: %s", txt)
	}
	if txt, isErr := call(t, cs, "admin_group_add", map[string]any{"username": "hugo", "groups": []string{"developers"}}); isErr || !strings.Contains(txt, "not synced") {
		t.Errorf("group add: %s", txt)
	}
}
