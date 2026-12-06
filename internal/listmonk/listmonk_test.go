package listmonk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Only the allowed routes reach the app: never raw SQL, bulk or "all"
// forms, settings, users, roles or imports; a page is at most 50.
func TestOnlyAllowedCalls(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.RequestURI())
		w.Write([]byte(`{"data":{"results":[],"total":0}}`))
	}))
	defer srv.Close()
	c := New(srv.URL)
	ctx := context.Background()
	for _, x := range []struct {
		method, path string
		q            url.Values
	}{
		{"DELETE", "/api/subscribers", nil},
		{"POST", "/api/subscribers/query/delete", nil},
		{"PUT", "/api/subscribers/query/blocklist", nil},
		{"GET", "/api/settings", nil},
		{"GET", "/api/users", nil},
		{"POST", "/api/import/subscribers", nil},
		{"DELETE", "/api/bounces", nil},
		{"DELETE", "/api/campaigns", nil},
		{"GET", "/api/subscribers", url.Values{"query": {"1=1"}}},
		{"DELETE", "/api/lists/1", url.Values{"all": {"true"}}},
		{"GET", "/api/subscribers/1/../../settings", nil},
	} {
		if err := c.Call(ctx, "t", x.method, x.path, x.q, nil, nil); err == nil {
			t.Errorf("%s %s %v: allowed", x.method, x.path, x.q)
		}
	}
	if len(got) != 0 {
		t.Fatalf("reached the app: %v", got)
	}
	var p Page[Subscriber]
	if err := c.Call(ctx, "t", "GET", "/api/subscribers", url.Values{"search": {"a"}, "per_page": {"all"}}, nil, &p); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "t", "GET", "/api/lists", url.Values{"per_page": {"10000"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got[0], "per_page=20") || !strings.Contains(got[1], "per_page=50") {
		t.Errorf("pages: %v", got)
	}
}

func TestNoAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		w.Write([]byte(`{"message":"unknown user"}`))
	}))
	defer srv.Close()
	err := New(srv.URL).Call(context.Background(), "t", "GET", "/api/lists", url.Values{}, nil, nil)
	if !errors.Is(err, ErrNoAccount) || !strings.Contains(err.Error(), "Ask an admin") {
		t.Errorf("%v", err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"message":"Invalid list IDs."}`))
	}))
	defer srv2.Close()
	err = New(srv2.URL).Call(context.Background(), "t", "POST", "/api/campaigns", url.Values{}, map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "400: Invalid list IDs.") {
		t.Errorf("%v", err)
	}
}

// The newsletter tools never reach users or roles; the admin sync reaches
// only them, and never deletes.
func TestAdminRoutesApart(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	c := New(srv.URL)
	ctx := context.Background()
	for _, x := range [][2]string{{"GET", "/api/users"}, {"POST", "/api/users"}, {"PUT", "/api/users/3"}, {"GET", "/api/roles/users"}} {
		if err := c.Call(ctx, "t", x[0], x[1], url.Values{}, nil, nil); err == nil {
			t.Errorf("newsletter tools reach %s %s", x[0], x[1])
		}
		if err := c.Admin(ctx, "t", x[0], x[1], nil, nil); err != nil {
			t.Errorf("admin sync can't reach %s %s: %v", x[0], x[1], err)
		}
	}
	for _, x := range [][2]string{{"DELETE", "/api/users/3"}, {"DELETE", "/api/users"}, {"POST", "/api/roles/users"},
		{"PUT", "/api/roles/users/1"}, {"GET", "/api/lists"}, {"PUT", "/api/users/3/twofa"}} {
		if err := c.Admin(ctx, "t", x[0], x[1], nil, nil); err == nil {
			t.Errorf("admin sync reaches %s %s", x[0], x[1])
		}
	}
	if len(got) != 4 {
		t.Errorf("calls: %v", got)
	}
}

// A status change sends back the stored role, list role and password login.
func TestUserWithStatus(t *testing.T) {
	var u User
	json.Unmarshal([]byte(`{"id":3,"username":"anna","email":"Anna@Co.example","name":"Anna","type":"user","status":"enabled",
		"password_login":true,"list_role_id":4,"user_role":{"id":1,"name":"Super Admin"}}`), &u)
	b, _ := json.Marshal(u.WithStatus("disabled"))
	if string(b) != `{"email":"anna@co.example","list_role_id":4,"name":"Anna","password_login":true,"status":"disabled","type":"user","user_role_id":1,"username":"anna"}` {
		t.Errorf("%s", b)
	}
	// As listmonk sends it: flat ids and nested objects; either alone works.
	var v User
	json.Unmarshal([]byte(`{"id":4,"username":"bo","email":"bo@co.example","type":"user","status":"enabled",
		"user_role_id":2,"user_role":{"id":2,"name":"Editor"},"list_role":{"id":7,"name":"L","lists":[]}}`), &v)
	if w := v.WithStatus("disabled"); w["user_role_id"] != 2 || w["list_role_id"] != 7 || !v.HasRole() {
		t.Errorf("%v", w)
	}
	if (User{}).HasRole() {
		t.Error("no role known, yet HasRole")
	}
}
