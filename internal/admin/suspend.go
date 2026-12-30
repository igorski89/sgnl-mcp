package admin

import (
	"context"
	"fmt"
	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// admin_suspend / admin_resume: a person's access everywhere, reversibly
// (as bin/sgnl-user-suspend did): a sabbatical, a suspected compromise, an
// investigation. Nothing is deleted; groups, mailbox, repos and files stay,
// and mail keeps arriving. Four places, because app passwords and tokens
// in three of them never go through the login server:
//
//  1. login server: the account is disabled (every session and token ends);
//  2. mail (Stalwart): the "authenticate" permission is switched off, which
//     also stops mail app passwords (only on plain user accounts: the mail
//     server's fork allows exactly that change, nothing else);
//  3. Forgejo: "prohibit login", which also stops git tokens;
//  4. file app (OpenCloud): the account is disabled, which also stops its
//     app tokens.
//
// Each step reads first and changes only what isn't there yet, so running
// it again finishes a half-done suspend or resume; every step runs even if
// another failed, and the result says which did.

type SuspendIn struct {
	Username string `json:"username" jsonschema:"the person's username (login name)"`
}

type SuspendOut struct {
	Done     string   `json:"done"`
	Username string   `json:"username"`
	Steps    []string `json:"steps" jsonschema:"each system: ✓ done or already so, ✗ failed or not changed (why)"`
	Failed   int      `json:"failed" jsonschema:"steps that didn't reach the wanted state"`
	Note     string   `json:"note,omitempty"`
	Sync     string   `json:"sync,omitempty" jsonschema:"what the automatic sync of the other apps' accounts did"`
}

// step: one system's state now and, if it needs changing, how.
type step struct {
	system string
	now    string // as the admin reads it
	key    string // the state for the confirmation's binding (no error text)
	ok     bool   // already as wanted (nothing to do)
	block  string // can't be changed here: why (a failure in the result)
	skip   string // not on this instance: why (neither done nor failed)
	do     func(context.Context) error
	did    string
}

// readTimeout: each system's read gets its own deadline, so one hanging
// backend leaves time for the others and the writes.
const readTimeout = 8 * time.Second

func (s step) question() string {
	switch {
	case s.skip != "":
		return s.system + ": skipped, " + s.skip
	case s.block != "":
		return s.system + ": " + s.now + " — NOT changed here: " + s.block
	case s.ok:
		return s.system + ": " + s.now + " (already)"
	default:
		return s.system + ": " + s.now + " → " + s.did
	}
}

// steps: the four systems for suspend (on false: resume), read at once.
func (t *Tools) steps(ctx context.Context, user string, u apiUser, suspend bool) []step {
	out := make([]step, 4)
	var wg sync.WaitGroup
	for i, f := range []func(context.Context) step{
		func(context.Context) step { return t.loginStep(user, u, suspend) },
		func(c context.Context) step { return t.mailStep(c, user, suspend) },
		func(c context.Context) step { return t.forgejoStep(c, user, suspend) },
		func(c context.Context) step { return t.filesStep(c, user, suspend) },
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, readTimeout)
			defer cancel()
			out[i] = f(c)
			if out[i].skip != "" {
				out[i].ok, out[i].key = true, "skipped"
			}
			if out[i].key == "" {
				out[i].key = out[i].now
				if out[i].block != "" && out[i].now == "unknown" {
					out[i].key = "unreadable"
				}
			}
		}()
	}
	wg.Wait()
	return out
}

func (t *Tools) loginStep(user string, u apiUser, suspend bool) step {
	l := step{system: "Login server"}
	l.now = map[bool]string{true: "disabled", false: "enabled"}[u.Disabled]
	l.ok = u.Disabled == suspend
	l.did = map[bool]string{true: "disabled (every session and token ends)", false: "enabled"}[suspend]
	l.do = func(ctx context.Context) error {
		return t.Write.send(ctx, "PATCH", "/users/"+esc(user), map[string]any{"disabled": suspend}, nil, false)
	}
	return l
}

func (t *Tools) mailStep(ctx context.Context, user string, suspend bool) step {
	m := step{system: "Mail"}
	switch addr := user + "@" + t.UserDomain; {
	case !t.has(AppMail):
		m.skip = t.absent(AppMail) + map[bool]string{true: ": block their mailbox where the company's mail is hosted",
			false: ": if their mailbox was blocked where the company's mail is hosted, unblock it there"}[suspend]
	case t.MailWrite == nil:
		m.now, m.block = "unknown", "the gateway has no mail key that may change accounts"
	case t.UserDomain == "":
		m.now, m.block = "unknown", "the company mail domain isn't configured on the gateway"
	case slices.Contains(t.mailProtected(), user):
		m.now, m.block = "a machine account", "machine accounts are never changed here"
	default:
		id, raw, err := t.mailAccount(ctx, addr)
		switch {
		case err != nil:
			m.now, m.block = "unknown", short(err.Error())
		case raw == nil:
			m.now, m.ok = "no mailbox "+addr, true
		default:
			state, perms, known := mailState(raw)
			roles, _ := raw["roles"].(map[string]any)
			switch {
			case !known || roles == nil || roles["@type"] == nil:
				m.now, m.key, m.block = "unknown", "unreadable", "the mail server didn't say the account's permissions and roles"
			case roles["@type"] != "User":
				m.now, m.block = "mail logins "+map[string]string{"active": "allowed", "suspended": "blocked"}[state], "administrator account, can't be suspended from here (needs full rights)"
				if state == "custom" {
					m.now = "custom mail permissions " + perms
				}
			case state == "custom":
				m.now, m.block = "custom mail permissions "+perms, "neither active nor suspended: left as it is"
			case suspend:
				m.now, m.ok = map[string]string{"active": "logins allowed", "suspended": "logins blocked"}[state], state == "suspended"
				m.did = "logins blocked (web, IMAP, SMTP, app passwords); mail still arrives"
			default:
				m.now, m.ok = map[string]string{"active": "logins allowed", "suspended": "logins blocked (authenticate off: by admin_suspend or set by hand on the mail server)"}[state], state == "active"
				m.did = "logins allowed"
			}
			want := permsActive
			if suspend {
				want = permsSuspended
			}
			m.do = func(ctx context.Context) error {
				return t.setAccount(ctx, id, map[string]any{"permissions": want})
			}
		}
	}
	return m
}

func (t *Tools) forgejoStep(ctx context.Context, user string, suspend bool) step {
	f := step{system: "Forgejo"}
	if t.Forgejo == nil && !t.has(AppForgejo) {
		f.skip = t.absent(AppForgejo)
	} else if t.Forgejo == nil {
		f.now, f.block = "unknown", "the gateway has no Forgejo key"
	} else if fu, err := t.Forgejo.user(ctx, user); err != nil {
		f.now, f.block = "unknown", short(err.Error())
	} else if fu == nil {
		f.now, f.ok = "no account (never logged in there)", true
	} else {
		f.now = map[bool]string{true: "login prohibited", false: "login allowed"}[fu.ProhibitLogin]
		f.ok = fu.ProhibitLogin == suspend
		f.did = map[bool]string{true: "login prohibited (web sessions and git tokens refused)", false: "login allowed"}[suspend]
		f.do = func(ctx context.Context) error { return t.Forgejo.setProhibit(ctx, user, fu, suspend) }
	}
	return f
}

func (t *Tools) filesStep(ctx context.Context, user string, suspend bool) step {
	d := step{system: "Files"}
	if t.Drive == nil && !t.has(AppFiles) {
		d.skip = t.absent(AppFiles)
	} else if t.Drive == nil {
		d.now, d.block = "unknown", "the gateway has no file-app access for admins"
	} else if fu, err := t.fileAccount(ctx, user); err != nil {
		d.now, d.block = "unknown", short(err.Error())
	} else if fu == nil {
		d.now, d.ok = "no account (never logged in there)", true
	} else {
		enabled := fu.Enabled == nil || *fu.Enabled
		d.now = map[bool]string{true: "account enabled", false: "account disabled"}[enabled]
		d.ok = enabled != suspend
		d.did = map[bool]string{true: "account disabled (apps and app tokens refused; files and shares untouched)", false: "account enabled"}[suspend]
		id := fu.ID
		d.do = func(ctx context.Context) error {
			return t.Drive.call(ctx, "PATCH", "/graph/v1.0/users/"+url.PathEscape(id), nil, map[string]any{"accountEnabled": !suspend}, nil)
		}
	}
	return d
}

func (t *Tools) mailProtected() []string {
	if len(t.MailProtected) > 0 {
		return t.MailProtected
	}
	return []string{"mcp-gateway", "ses-relay"}
}

// mailAccount: the person's mail account (id and raw, with permissions and
// roles); nil raw: none.
func (t *Tools) mailAccount(ctx context.Context, addr string) (string, map[string]any, error) {
	accts, domains, err := directory(ctx, t.MailWrite, "permissions", "roles")
	if err != nil {
		return "", nil, fmt.Errorf("the mail server didn't answer: %w", err)
	}
	var id string
	n := 0
	for _, m := range accountsFrom(accts, domains) {
		if m.Kind == "person" && (strings.EqualFold(m.Address, addr) || strings.EqualFold(m.Name, addr)) {
			id = m.accountID
			n++
		}
	}
	if n > 1 {
		return "", nil, fmt.Errorf("%d mail accounts match %s", n, addr)
	}
	for _, a := range accts {
		if id != "" && str(a, "id") == id {
			return id, a, nil
		}
	}
	return "", nil, nil
}

// fileAccount: the person's file-app account, nil if there is none.
func (t *Tools) fileAccount(ctx context.Context, user string) (*fileUserFull, error) {
	var r struct{ Value []fileUserFull }
	q := url.Values{"$select": {"id,onPremisesSamAccountName,accountEnabled"}}
	if err := t.Drive.call(ctx, "GET", "/graph/v1.0/users", q, nil, &r); err != nil {
		return nil, err
	}
	for i, u := range r.Value {
		if strings.EqualFold(u.Username, user) {
			return &r.Value[i], nil
		}
	}
	return nil, nil
}

func (t *Tools) suspend(ctx context.Context, req *mcp.CallToolRequest, in SuspendIn) (*mcp.CallToolResult, SuspendOut, error) {
	return t.suspendResume(ctx, req, in, true)
}

func (t *Tools) resume(ctx context.Context, req *mcp.CallToolRequest, in SuspendIn) (*mcp.CallToolResult, SuspendOut, error) {
	return t.suspendResume(ctx, req, in, false)
}

func (t *Tools) suspendResume(ctx context.Context, req *mcp.CallToolRequest, in SuspendIn, suspend bool) (*mcp.CallToolResult, SuspendOut, error) {
	user := strings.ToLower(strings.TrimSpace(in.Username))
	if !reUsername.MatchString(user) {
		return nil, SuspendOut{}, fmt.Errorf("username: a login name: a lowercase letter first, then 1 to 63 lowercase letters, digits, '.', '_' or '-'")
	}
	verb := map[bool]string{true: "suspend", false: "resume"}[suspend]
	if user == actor(ctx) {
		return nil, SuspendOut{}, fmt.Errorf("you can't %s yourself here: another admin can", verb)
	}
	if t.FirstAdmin != "" && user == t.FirstAdmin {
		return nil, SuspendOut{}, fmt.Errorf("%s is the instance's first admin: whoever runs the instance does that on the server", user)
	}
	u, err := t.lookup(ctx, user)
	if err != nil {
		return nil, SuspendOut{}, err
	}
	steps := t.steps(ctx, user, u, suspend)
	var lines, keys []string
	todo := 0
	for _, s := range steps {
		lines = append(lines, s.question())
		keys = append(keys, s.system+"="+s.key)
		if !s.ok && s.block == "" {
			todo++
		}
	}
	if todo == 0 {
		return nil, SuspendOut{Done: "nothing to change", Username: user, Steps: lines, Failed: blocked(steps),
			Note: fmt.Sprintf("Every system the gateway can change is already %sed.", map[bool]string{true: "suspend", false: "resum"}[suspend])}, nil
	}
	var res *mcp.CallToolResult
	var ok bool
	if suspend {
		q := fmt.Sprintf("SUSPEND %s everywhere? They lose every login and app token now.\n\n- %s\n\nNothing is deleted: %s. admin_resume gives it back.\n\nType their username, %s, to confirm.",
			user, strings.Join(lines, "\n- "), t.kept(), user)
		res, ok, err = t.Ask.AskTyped(ctx, req, confirm.Lines(q), u.bind()+"\n"+strings.Join(keys, "\n"), "username", user)
	} else {
		q := fmt.Sprintf("Resume %s: give their access back?\n\n- %s\n\nIf this was a suspected compromise: %s.",
			user, strings.Join(lines, "\n- "), t.compromised("first"))
		res, ok, err = t.Ask.Ask(ctx, req, confirm.Lines(q), u.bind()+"\n"+strings.Join(keys, "\n"))
	}
	if err != nil || res != nil {
		return res, SuspendOut{}, err
	}
	if !ok {
		return nil, SuspendOut{}, errDecl
	}
	errs := make([]error, len(steps))
	for i, s := range steps {
		if s.block == "" && !s.ok {
			errs[i] = s.do(ctx)
		}
	}
	// A ✓ only for what reads back as wanted.
	var after []step
	if u2, err := t.lookup(ctx, user); err == nil {
		after = t.steps(ctx, user, u2, suspend)
	}
	out := SuspendOut{Username: user, Steps: []string{}}
	for i, s := range steps {
		switch {
		case s.skip != "":
			out.Steps = append(out.Steps, "– "+s.system+": skipped: "+s.skip)
		case s.block != "":
			out.Steps = append(out.Steps, "✗ "+s.system+": not changed: "+s.block)
			out.Failed++
		case errs[i] != nil:
			out.Steps = append(out.Steps, "✗ "+s.system+": failed: "+short(errs[i].Error()))
			out.Failed++
		case after == nil || !after[i].ok:
			now := "unknown"
			if after != nil {
				now = after[i].now
			}
			out.Steps = append(out.Steps, "✗ "+s.system+": sent, but it reads back as "+now)
			out.Failed++
		case s.ok:
			out.Steps = append(out.Steps, "✓ "+s.system+": already "+s.now)
		default:
			out.Steps = append(out.Steps, "✓ "+s.system+": "+s.did)
		}
	}
	out.Done = map[bool]string{true: "suspended", false: "resumed"}[suspend]
	if out.Failed > 0 {
		out.Done += fmt.Sprintf(" except %d system(s): run admin_%s again once fixed, or do those by hand", out.Failed, verb)
	}
	out.Note = "Done with the admin's confirmation. "
	if suspend {
		if t.has(AppMail) {
			out.Note += "Mail apps connected right now stay connected until they reconnect. "
		}
		out.Note += "Check with admin_offboarding. " + t.vaultNote()
	} else {
		out.Note += "If this was a suspected compromise: " + t.compromised("") + ". " + t.vaultNote()
	}
	out.Note = strings.TrimSpace(out.Note)
	out.Sync = t.autoSync(ctx)
	return nil, out, nil
}

// kept: what a suspend leaves, in the question.
func (t *Tools) kept() string {
	k := []string{"groups"}
	if t.has(AppMail) {
		k = append(k, "mailbox")
	}
	if t.has(AppForgejo) {
		k = append(k, "repos")
	}
	if t.has(AppFiles) {
		k = append(k, "files")
	}
	s := joinAnd(k) + " stay"
	if t.has(AppMail) {
		s += ", mail keeps arriving"
	}
	return s
}

// compromised: what to do on resuming after a suspected compromise;
// first: "first" in the question.
func (t *Tools) compromised(first string) string {
	s := "a new password and passkey"
	if first != "" {
		s += " " + first
	}
	s += " (admin_setup_email)"
	var c []string
	if t.has(AppMail) {
		c = append(c, "mail app passwords")
	}
	if t.has(AppForgejo) {
		c = append(c, "git tokens")
	}
	if len(c) > 0 {
		s += ", and they replace their " + joinAnd(c)
	}
	return s
}

func blocked(steps []step) int {
	n := 0
	for _, s := range steps {
		if s.block != "" {
			n++
		}
	}
	return n
}
