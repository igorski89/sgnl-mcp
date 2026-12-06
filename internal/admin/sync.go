package admin

import (
	"context"
	"errors"
	"fmt"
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
// only. "" when there is nothing to sync with. Never an error: the
// change itself is done; the result says what the sync did.
func (t *Tools) autoSync(ctx context.Context) string {
	if t.News == nil {
		return ""
	}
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

// ---- admin_sync

type SyncIn struct {
	Apply bool `json:"apply,omitempty" jsonschema:"false (default): only show what would change; true: change it, after the admin confirms the list"`
}

type SyncOut struct {
	Changes []string `json:"changes" jsonschema:"what the newsletter app needs (or got) to match the login server"`
	Done    []string `json:"done,omitempty"`
	Failed  []string `json:"failed,omitempty"`
	Members int      `json:"members" jsonschema:"people with an email in the login server's group"`
	Note    string   `json:"note,omitempty"`
}

func (t *Tools) sync(ctx context.Context, req *mcp.CallToolRequest, in SyncIn) (*mcp.CallToolResult, SyncOut, error) {
	tok, err := t.NewsToken(ctx)
	if err != nil {
		return nil, SyncOut{}, newsErr(err)
	}
	p, err := t.planNews(ctx, tok)
	if err != nil {
		return nil, SyncOut{}, err
	}
	out := SyncOut{Changes: []string{}, Members: p.members}
	for _, c := range p.changes {
		out.Changes = append(out.Changes, c.line)
	}
	if len(p.changes) == 0 {
		out.Note = "The newsletter app's accounts match the login server: nothing to change."
		return nil, out, nil
	}
	if p.shrunk != "" {
		out.Note = "CAREFUL: " + p.shrunk + ". If the login server is right (e.g. several people left), apply asks the admin to type " + t.syncGroup() + ". "
	}
	if !in.Apply {
		out.Note += "Dry run: nothing changed. Call again with apply=true to make these changes (the admin confirms the list first)."
		return nil, out, nil
	}
	removals := 0
	for _, c := range p.changes {
		if c.remove {
			removals++
		}
	}
	first := fmt.Sprintf("Change %d newsletter (listmonk) account(s) to match the login server?", len(p.changes))
	if removals > 0 {
		first = fmt.Sprintf("Change %d newsletter (listmonk) account(s), DISABLING %d not in %s?", len(p.changes), removals, t.syncGroup())
	}
	q := first + "\n\n- " + strings.Join(out.Changes, "\n- ") + "\n\nNothing is deleted; API users are never touched."
	var res *mcp.CallToolResult
	var ok bool
	if p.shrunk != "" {
		q = "CAREFUL: " + p.shrunk + ".\n\n" + q + "\n\nIf that is right, type " + t.syncGroup() + " to confirm."
		res, ok, err = t.Ask.AskTyped(ctx, req, q, strings.Join(out.Changes, "\n"), "group", t.syncGroup())
	} else {
		res, ok, err = t.Ask.Ask(ctx, req, q, strings.Join(out.Changes, "\n"))
	}
	if err != nil || res != nil {
		return res, SyncOut{}, err
	}
	if !ok {
		return nil, SyncOut{}, errDecl
	}
	out.Done, out.Failed = t.applyNews(ctx, tok, p, true)
	out.Note = "Done with the admin's confirmation."
	if len(out.Failed) > 0 {
		out.Note += " Some changes failed: see failed; run admin_sync again once fixed."
	}
	return nil, out, nil
}
