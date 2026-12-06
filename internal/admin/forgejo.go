package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/igorski89/sgnl-mcp/internal/audit"
)

// Forgejo: the code app's admin API with a dedicated site admin's token
// (scope write:admin). Only two calls, both in forgejoAllowed: list the
// accounts, and switch one account's "prohibit login" (which also stops
// its git tokens), with its login source sent back as it is.
type Forgejo struct {
	Base  string // https://git.<apps domain>
	Token string
	HTTP  *http.Client
}

var reForgejoUser = regexp.MustCompile(`^/api/v1/admin/users/[a-z0-9][a-z0-9._-]{0,63}$`)

func forgejoAllowed(method, path string, body map[string]any) error {
	switch {
	case method == "GET" && path == "/api/v1/admin/users":
		return nil
	case method == "PATCH" && reForgejoUser.MatchString(path):
		if keys := slices.Sorted(maps.Keys(body)); !slices.Equal(keys, []string{"login_name", "prohibit_login", "source_id"}) {
			return fmt.Errorf("a Forgejo account is only ever changed in prohibit_login (with its login source as it is)")
		}
		if _, ok := body["prohibit_login"].(bool); !ok {
			return fmt.Errorf("prohibit_login: true or false")
		}
		return nil
	}
	return fmt.Errorf("the gateway doesn't call Forgejo's %s %s", method, path)
}

type fjUser struct {
	Login         string `json:"login"`
	LoginName     string `json:"login_name"`
	SourceID      int64  `json:"source_id"`
	ProhibitLogin bool   `json:"prohibit_login"`
	IsAdmin       bool   `json:"is_admin"`
}

func (f *Forgejo) call(ctx context.Context, method, path string, q url.Values, body map[string]any, out any) error {
	var raw []byte
	var parsed map[string]any
	if body != nil {
		raw, _ = json.Marshal(body)
		_ = json.Unmarshal(raw, &parsed)
	}
	if err := forgejoAllowed(method, path, parsed); err != nil {
		return err
	}
	u := strings.TrimRight(f.Base, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if raw != nil {
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequestWithContext(ctx, method, u, rd)
	req.Header.Set("Authorization", "token "+f.Token)
	req.Header.Set("Accept", "application/json")
	if raw != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Forgejo didn't answer: %w", err)
	}
	defer resp.Body.Close()
	audit.Backend(ctx, "forgejo", method, path, resp.StatusCode)
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct{ Message string }
		_ = json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("Forgejo answered %d: %s", resp.StatusCode, short(e.Message))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// user: the account with this login, nil if there is none (never logged
// in there).
func (f *Forgejo) user(ctx context.Context, login string) (*fjUser, error) {
	for page := 1; page <= 100; page++ {
		var us []fjUser
		if err := f.call(ctx, "GET", "/api/v1/admin/users", url.Values{"limit": {"50"}, "page": {strconv.Itoa(page)}}, nil, &us); err != nil {
			return nil, err
		}
		for i := range us {
			if strings.EqualFold(us[i].Login, login) {
				return &us[i], nil
			}
		}
		if len(us) < 50 {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("Forgejo lists more than 5000 accounts")
}

// setProhibit: by the validated login name (Forgejo matches it
// case-insensitively), the login source sent back as it is.
func (f *Forgejo) setProhibit(ctx context.Context, login string, u *fjUser, prohibit bool) error {
	return f.call(ctx, "PATCH", "/api/v1/admin/users/"+url.PathEscape(login), nil, map[string]any{
		"login_name": u.LoginName, "source_id": u.SourceID, "prohibit_login": prohibit}, nil)
}
