package admin

import (
	"context"
	"errors"
	"fmt"
	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"maps"
	"slices"
	"strings"

	"github.com/igorski89/sgnl-mcp/internal/listmonk"
	"github.com/igorski89/sgnl-mcp/internal/textx"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Accounts in the other apps follow the login server (as bin/sgnl-listmonk-sync
// did, igor 2026-12-06: the gateway is the admins' primary way):
//
//   - listmonk (the newsletter app): everyone in SyncGroup with an email has
//     a listmonk user, matched by email, created with NewsRole and password
//     login off; its status follows their login. A user (type user) whose
//     email isn't in SyncGroup is disabled, never deleted. API users are
//     never touched.
//
// Changes go through listmonk's API as the calling admin (their own
// exchanged token: admins are listmonk super admins), so listmonk shows who
// made them. After an admin's change to people or groups the sync runs by
// itself, but only adds or blocks (create, enable, disable as the login
// says); removing people (disabling those no longer in SyncGroup) happens
// only in admin_sync after the admin confirms the list.

// syncShrink: a run is refused when the login server lists more than this
// share fewer people than the app has enabled (a failed or short lookup
// must not block everyone).
const syncShrink = 0.25

// nlChange: one change to a listmonk user.
type nlChange struct {
	kind   string // create | enable | disable
	line   string
	member apiUser
	user   listmonk.User
	remove bool // a removal (not in SyncGroup): only in admin_sync
}

type nlPlan struct {
	changes []nlChange
	members int
	roleID  int
	// shrunk: the login server lists more than syncShrink fewer people
	// than the app has enabled: automatic runs change nothing, admin_sync
	// only after the admin types the group's name.
	shrunk string
}

func (t *Tools) syncGroup() string {
	if t.SyncGroup != "" {
		return t.SyncGroup
	}
	return usersGroup
}

func (t *Tools) newsRole() string {
	if t.NewsRole != "" {
		return t.NewsRole
	}
	return "Super Admin"
}

// planNews: what the newsletter app needs to match the login server.
func (t *Tools) planNews(ctx context.Context, tok string) (nlPlan, error) {
	all, err := t.allUsers(ctx)
	if err != nil {
		return nlPlan{}, fmt.Errorf("the login server didn't answer: %w", err)
	}
	want := map[string]apiUser{}
	for _, u := range all {
		if e := strings.ToLower(strings.TrimSpace(u.Email)); e != "" && slices.Contains(u.Groups, t.syncGroup()) {
			want[e] = u
		}
	}
	var users []listmonk.User
	if err := t.News.Admin(ctx, tok, "GET", "/api/users", nil, &users); err != nil {
		return nlPlan{}, newsErr(err)
	}
	var roles []listmonk.Role
	if err := t.News.Admin(ctx, tok, "GET", "/api/roles/users", nil, &roles); err != nil {
		return nlPlan{}, newsErr(err)
	}
	p := nlPlan{members: len(want)}
	for _, r := range roles {
		if r.Name == t.newsRole() {
			p.roleID = r.ID
		}
	}
	have := map[string]listmonk.User{}
	enabled := 0
	for _, u := range users {
		if u.Type != "user" || u.Mail() == "" {
			continue
		}
		have[u.Mail()] = u
		if u.Status == "enabled" {
			enabled++
		}
	}
	if len(want) == 0 {
		return nlPlan{}, fmt.Errorf("the login server lists nobody with an email in %s: nothing is changed. Check admin_groups", t.syncGroup())
	}
	if enabled > 0 && float64(len(want)) < float64(enabled)*(1-syncShrink) {
		p.shrunk = fmt.Sprintf("the login server lists %d people in %s, the newsletter app has %d enabled: more than %d%% fewer",
			len(want), t.syncGroup(), enabled, int(syncShrink*100))
	}
	for _, e := range slices.Sorted(maps.Keys(want)) {
		m := want[e]
		st := map[bool]string{false: "enabled", true: "disabled"}[m.Disabled]
		u, ok := have[e]
		switch {
		case !ok:
			if p.roleID == 0 {
				return nlPlan{}, fmt.Errorf("the newsletter app has no user role %q: new accounts can't be created", t.newsRole())
			}
			p.changes = append(p.changes, nlChange{kind: "create", member: m,
				line: fmt.Sprintf("create %s (%s, %s%s)", m.Username, e, t.newsRole(), map[bool]string{true: ", disabled", false: ""}[m.Disabled])})
		case u.Status != st:
			p.changes = append(p.changes, nlChange{kind: st[:len(st)-1], member: m, user: u,
				line: fmt.Sprintf("%s: %s (as their login)", m.Username, st)})
		}
	}
	for _, e := range slices.Sorted(maps.Keys(have)) {
		if u := have[e]; want[e].Username == "" && u.Status != "disabled" {
			p.changes = append(p.changes, nlChange{kind: "disable", user: u, remove: true,
				line: fmt.Sprintf("%s (%s): disabled (not in %s)", short(textx.Visible(oneLine(u.Username))), short(textx.Visible(oneLine(e))), t.syncGroup())})
		}
	}
	return p, nil
}

func newsErr(err error) error {
	if errors.Is(err, listmonk.ErrNoAccount) {
		return fmt.Errorf("the sync acts as you, and %w", err)
	}
	return err
}

// applyNews: the changes, each on its own; what was done and what failed.
func (t *Tools) applyNews(ctx context.Context, tok string, p nlPlan, removals bool) (done, failed []string) {
	for _, c := range p.changes {
		if c.remove && !removals {
			continue
		}
		var err error
		switch c.kind {
		case "create":
			name := strings.TrimSpace(c.member.DisplayName)
			if name == "" {
				name = c.member.Username
			}
			st := map[bool]string{false: "enabled", true: "disabled"}[c.member.Disabled]
			err = t.News.Admin(ctx, tok, "POST", "/api/users", map[string]any{"username": c.member.Username,
				"email": strings.ToLower(c.member.Email), "name": name, "type": "user", "status": st,
				"password_login": false, "user_role_id": p.roleID}, nil)
		default:
			if !c.user.HasRole() {
				err = errors.New("its role isn't known, so it isn't changed (do it in listmonk)")
				break
			}
			err = t.News.Admin(ctx, tok, "PUT", listmonk.Path("/api/users/:id", c.user.ID), c.user.WithStatus(c.kind+"d"), nil)
		}
		if err != nil {
			failed = append(failed, c.line+": "+short(err.Error()))
		} else {
			done = append(done, c.line)
		}
	}
	return done, failed
}

// autoSync: after an admin's change to people or groups: adds and blocks
// only. "" when there is nothing to sync with. Never an error: the change
// itself is done; the result says what the sync did.
func (t *Tools) autoSync(ctx context.Context) string {
	var out []string
	if t.News != nil {
		out = append(out, t.autoNews(ctx))
	}
	if t.Vault != nil {
		out = append(out, t.autoVault(ctx))
	}
	return strings.Join(out, " | ")
}

func (t *Tools) autoNews(ctx context.Context) string {
	tok, err := t.NewsToken(ctx)
	if err != nil {
		return "newsletter accounts: not synced (" + short(err.Error()) + "); run admin_sync"
	}
	p, err := t.planNews(ctx, tok)
	if err == nil && p.shrunk != "" {
		err = errors.New(p.shrunk + ", so nothing is changed")
	}
	if err != nil {
		return "newsletter accounts: not synced (" + short(err.Error()) + "); run admin_sync"
	}
	done, failed := t.applyNews(ctx, tok, p, false)
	var parts []string
	if len(done) > 0 {
		parts = append(parts, "done: "+strings.Join(done, "; "))
	}
	if len(failed) > 0 {
		parts = append(parts, "FAILED: "+strings.Join(failed, "; ")+" (run admin_sync)")
	}
	if n := len(p.changes) - len(done) - len(failed); n > 0 {
		parts = append(parts, fmt.Sprintf("%d removal(s) left for admin_sync", n))
	}
	if len(parts) == 0 {
		return "newsletter accounts: in sync"
	}
	return "newsletter accounts: " + strings.Join(parts, "; ")
}

// autoVault: the import without overwriteExisting: new people invited,
// disabled ones revoked, the managed groups set; nobody removed.
func (t *Tools) autoVault(ctx context.Context) string {
	p, err := t.planVault(ctx)
	if err == nil {
		err = t.Vault.importOrg(ctx, p.body)
	}
	if err != nil {
		return "password manager: not synced (" + short(err.Error()) + "); run admin_sync"
	}
	return fmt.Sprintf("password manager: members and groups sent (%d people; nobody removed, admin_sync does that). %s", len(p.body.Members), vaultLeft)
}

// ---- admin_sync

type SyncIn struct {
	Apply bool   `json:"apply,omitempty" jsonschema:"false (default): only show what would change; true: change it, after the admin confirms the list"`
	App   string `json:"app,omitempty" jsonschema:"newsletter, vault (the password manager), or empty for both"`
}

type SyncOut struct {
	Changes []string `json:"changes" jsonschema:"what the newsletter app needs (or got) to match the login server"`
	Vault   []string `json:"vault,omitempty" jsonschema:"what is sent to the password manager (it can't be read back, so it's always sent whole)"`
	Done    []string `json:"done,omitempty"`
	Failed  []string `json:"failed,omitempty"`
	Members int      `json:"members" jsonschema:"people with an email in the login server's group"`
	Note    string   `json:"note,omitempty"`
}

func (t *Tools) sync(ctx context.Context, req *mcp.CallToolRequest, in SyncIn) (*mcp.CallToolResult, SyncOut, error) {
	news, vault := t.News != nil, t.Vault != nil
	switch in.App {
	case "":
	case "newsletter":
		vault = false
	case "vault":
		news = false
	default:
		return nil, SyncOut{}, fmt.Errorf("app: newsletter, vault, or empty for both")
	}
	if !news && !vault {
		if in.App == "vault" && t.absent(AppVault) != "" {
			return nil, SyncOut{}, fmt.Errorf("nothing to sync: %s", t.absent(AppVault))
		}
		return nil, SyncOut{}, fmt.Errorf("the gateway has no %s connection to sync", map[string]string{"": "app", "newsletter": "newsletter", "vault": "password manager"}[in.App])
	}
	out := SyncOut{Changes: []string{}}
	var notes []string
	var tok string
	var p nlPlan
	if news {
		var err error
		if tok, err = t.NewsToken(ctx); err != nil {
			return nil, SyncOut{}, newsErr(err)
		}
		if p, err = t.planNews(ctx, tok); err != nil {
			return nil, SyncOut{}, err
		}
		out.Members = p.members
		for _, c := range p.changes {
			out.Changes = append(out.Changes, c.line)
		}
		if len(p.changes) == 0 {
			notes = append(notes, "The newsletter app's accounts match the login server.")
		}
		if p.shrunk != "" {
			notes = append(notes, "CAREFUL: "+p.shrunk+". If the login server is right (e.g. several people left), apply asks the admin to type "+t.syncGroup()+".")
		}
	}
	var vp vaultPlan
	if vault {
		var err error
		if vp, err = t.planVault(ctx); err != nil {
			return nil, SyncOut{}, err
		}
		out.Vault = vp.lines
		keyOK := "the organisation key is accepted"
		if err := t.Vault.check(ctx); err != nil {
			keyOK = "THE ORGANISATION KEY ISN'T ACCEPTED (" + short(err.Error()) + "): fix it before applying"
		}
		notes = append(notes, "Password manager ("+keyOK+"): the key can't read the vault, so this is what is sent, whole; on apply, members from earlier syncs who aren't listed are REMOVED (people invited by hand and owners stay). "+vaultLeft)
	}
	if len(p.changes) == 0 && !vault {
		out.Note = strings.Join(append(notes, "Nothing to change."), " ")
		return nil, out, nil
	}
	if !in.Apply {
		out.Note = strings.Join(append(notes, "Dry run: nothing changed. Call again with apply=true to make these changes (the admin confirms the list first)."), " ")
		return nil, out, nil
	}

	var parts []string
	typed := false
	if len(p.changes) > 0 {
		removals := 0
		for _, c := range p.changes {
			if c.remove {
				removals++
			}
		}
		first := fmt.Sprintf("Newsletter (listmonk): change %d account(s) to match the login server", len(p.changes))
		if removals > 0 {
			first = fmt.Sprintf("Newsletter (listmonk): change %d account(s), DISABLING %d not in %s", len(p.changes), removals, t.syncGroup())
		}
		sec := first + " (nothing deleted; API users never touched):\n- " + strings.Join(out.Changes, "\n- ")
		if p.shrunk != "" {
			sec = "CAREFUL: " + p.shrunk + ".\n" + sec
			typed = true
		}
		parts = append(parts, sec)
	}
	if vault {
		parts = append(parts, "Password manager: set the synced members and groups to exactly this; synced members not listed are REMOVED (people invited by hand and owners stay), disabled logins revoked, new people invited by email:\n- "+strings.Join(vp.lines, "\n- "))
		typed = true
	}
	q := "Sync the other apps' accounts with the login server?\n\n" + strings.Join(parts, "\n\n")
	bind := strings.Join(out.Changes, "\n") + "\n" + strings.Join(vp.lines, "\n")
	var res *mcp.CallToolResult
	var ok bool
	var err error
	if typed {
		q += "\n\nIf that is right, type " + t.syncGroup() + " to confirm."
		res, ok, err = t.Ask.AskTyped(ctx, req, confirm.Lines(q), bind, "group", t.syncGroup())
	} else {
		res, ok, err = t.Ask.Ask(ctx, req, confirm.Lines(q), bind)
	}
	if err != nil || res != nil {
		return res, SyncOut{}, err
	}
	if !ok {
		return nil, SyncOut{}, errDecl
	}
	if len(p.changes) > 0 {
		out.Done, out.Failed = t.applyNews(ctx, tok, p, true)
	}
	if vault {
		vp.body.OverwriteExisting = true
		if err := t.Vault.importOrg(ctx, vp.body); err != nil {
			out.Failed = append(out.Failed, "password manager: "+short(err.Error()))
		} else {
			out.Done = append(out.Done, fmt.Sprintf("password manager: organisation set (%d members, %d groups)", len(vp.body.Members), len(vp.body.Groups)))
		}
	}
	out.Note = "Done with the admin's confirmation."
	if vault {
		out.Note += " " + vaultLeft
	}
	if len(out.Failed) > 0 {
		out.Note += " Some changes failed: see failed; run admin_sync again once fixed."
	}
	return nil, out, nil
}
