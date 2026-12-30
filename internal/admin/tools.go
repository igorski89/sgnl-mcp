package admin

import (
	"context"
	"errors"
	"fmt"
	"github.com/igorski89/sgnl-mcp/internal/audit"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/igorski89/sgnl-mcp/internal/auth"
	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"github.com/igorski89/sgnl-mcp/internal/listmonk"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tools: the admin endpoint's tools: reads with API; changes to people
// and groups (write.go) only with Write, each confirmed by the admin.
type Tools struct {
	API    *Client
	Admins []string // groups whose members may use them (default: admins)
	// Write: the gateway's admin write client (scopes authelia.admin.read
	// and .write). nil: no write tools.
	Write *Client
	// Ask: asks the admin to confirm a change (the same rule as the
	// person's own confirmed actions).
	Ask *confirm.Asker
	// Instance: the operator's name for this instance (bin/sgnl-* --instance),
	// shown in hints that point at the operator's tools. "": a placeholder.
	Instance string
	// UserDomain: the company domain of people's addresses
	// (<username>@UserDomain). "": no admin_invite or admin_finish_invite.
	UserDomain string
	// Domains: the company's other mail domains (an invitation's set-up
	// address there is marked a company mailbox).
	Domains []string
	// Grafana: the instance's monitoring, called as the admin (nil: no
	// ops_alerts, ops_host, ops_apps, ops_backups).
	Grafana *Grafana
	// Mail: the mail server's management API with the gateway's read-only
	// key (nil: no mail admin tools).
	Mail *Stalwart
	// MailWrite: the gateway's mail key that may also change accounts
	// (read + update; Write set). nil: no mail changes. Needs Ask.
	MailWrite *Stalwart
	// Audit: the audit trail (nil: none).
	Audit *audit.Store
	// Files: the file app's project spaces, as the admin (nil: no
	// files_space tools). Changes need Ask too.
	Files *Files
	// MailGroupCreate: offer mail_group_create (needs the mail server's
	// group-create exemption and sysAccountCreate on the write key).
	MailGroupCreate bool
	// MailProtected: mail accounts never changed here (machine accounts;
	// default mcp-gateway, ses-relay). People also need a login account.
	MailProtected []string
	// CertHosts: public hosts whose certificates ops_certs checks.
	CertHosts []string
	// FreeBusyShared: the instance shares everyone's free/busy by an
	// operator sync; finishing an invitation reminds to run it.
	FreeBusyShared bool
	// News: the newsletter app (listmonk), whose accounts follow the login
	// server (sync.go), changed as the calling admin with NewsToken. nil: no
	// admin_sync and no sync after changes.
	News      *listmonk.Client
	NewsToken func(ctx context.Context) (string, error)
	// SyncGroup: whose accounts the apps get (default sgnl_users); NewsRole:
	// the listmonk user role new accounts get (default "Super Admin").
	SyncGroup, NewsRole string
	// Forgejo: the code app's admin API (a site admin's write:admin token);
	// Drive: the file app's accounts, as the admin. Both for admin_suspend
	// and admin_resume (nil: that system isn't changed, and the result says
	// so). FirstAdmin: never suspended here (the operator does that).
	// Vault: the password manager's organisation (its API key): members and
	// groups follow the login server in admin_sync and after each change.
	Vault      *Vault
	Forgejo    *Forgejo
	Drive      *Files
	FirstAdmin string
	// GroupApps: what the instance's own groups open, shown when someone
	// is added or removed (SGNL's own groups are built in).
	GroupApps map[string]string
	// Absent: apps not on this instance (AppMail, …) → why (NoApp, or
	// VaultNotSetUp). Suspend, resume and offboarding skip them.
	Absent map[string]string
	// Replay: the operator's function that replays inbound mail waiting in
	// AWS (nil: no mail_inbound_waiting, mail_inbound_replay).
	Replay *Replay
}

const callTimeout = 30 * time.Second

// timeoutFor: a call's time limit; a replay run alone takes up to a minute.
func timeoutFor(tool string) time.Duration {
	if tool == "mail_inbound_replay" {
		return replayCallTimeout
	}
	return callTimeout
}

func (t *Tools) Register(s *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	add(t, s, &mcp.Tool{Name: "admin_users", Annotations: ro,
		Description: "All people with an account: username, email, name, groups, and whether the account is disabled."}, t.users)
	add(t, s, &mcp.Tool{Name: "admin_user", Annotations: ro,
		Description: "One person in detail: groups, disabled, which kinds of credentials they have (password, passkey, one-time codes), how many login sessions, created and changed when."}, t.user)
	add(t, s, &mcp.Tool{Name: "admin_groups", Annotations: ro,
		Description: "All groups, with their members' usernames."}, t.groups)
	add(t, s, &mcp.Tool{Name: "admin_events", Annotations: ro,
		Description: "Recent login attempts (successful or not, from which IP), newest first; optionally for one person."}, t.events)
	add(t, s, &mcp.Tool{Name: "admin_audit", Annotations: ro,
		Description: "Recent changes to accounts and groups (who changed what), newest first; optionally for one person."}, t.audit)
	add(t, s, &mcp.Tool{Name: "admin_offboarding", Annotations: ro,
		Description: t.offboardingWhat()}, t.offboarding)
	if t.Audit != nil {
		add(t, s, &mcp.Tool{Name: "mcp_audit_search", Annotations: ro,
			Description: "Search the gateway's audit trail: every tool call through SGNL MCP (people's and admins'), with the question shown, the answer given and what was done. By person, tool, time, call or target. People's own calls show only who, what and targets, never content."}, t.auditSearch)
	}
	if t.Grafana != nil {
		add(t, s, &mcp.Tool{Name: "ops_alerts", Annotations: ro,
			Description: "Alerts firing now (most severe first): name, severity, since when, summary; silenced ones listed after."}, t.alerts)
		add(t, s, &mcp.Tool{Name: "ops_host", Annotations: ro,
			Description: "The server: disk, memory and CPU now and their worst in 24 h, a 24 h disk forecast, load, out-of-memory kills, up since."}, t.host)
		add(t, s, &mcp.Tool{Name: "ops_apps", Annotations: ro,
			Description: "Every app container: the deploy version, started when (≈ last deploy), restarts in 24 h, memory against its limit."}, t.appsStatus)
		add(t, s, &mcp.Tool{Name: "ops_backups", Annotations: ro,
			Description: "Backups: per job the last successful run and its age, whether the last run is unfinished (failed or still running); the last successful restore drill."}, t.backups)
	}
	if t.Mail != nil {
		const noContent = " Never any mail content."
		add(t, s, &mcp.Tool{Name: "mail_mailboxes", Annotations: ro,
			Description: "Every mailbox on the mail server: shared (group) mailboxes with their members, and people, with addresses, aliases and quota used." + noContent}, t.mailboxes)
		add(t, s, &mcp.Tool{Name: "mail_mailbox", Annotations: ro,
			Description: "One mailbox (person or shared) by name, address or alias: addresses, aliases, members or the shared mailboxes they're in, quota and used." + noContent}, t.mailbox)
		add(t, s, &mcp.Tool{Name: "mail_queue", Annotations: ro,
			Description: "Outbound mail still waiting in the queue: sender, recipients with status (scheduled, failing and why), retries, when it gives up. Optionally only to or from an address." + noContent}, t.queue)
		add(t, s, &mcp.Tool{Name: "mail_delivery", Annotations: ro,
			Description: "Was mail to this address delivered? Shows anything to it still queued or failing, and explains what an empty answer means." + noContent}, t.delivery)
	}
	if t.Replay != nil {
		add(t, s, &mcp.Tool{Name: "mail_inbound_waiting", Annotations: ro,
			Description: "Inbound mail waiting in AWS: mail received for the company's addresses that couldn't be handed to the mail server (e.g. during an outage), kept 14 days. Counts only, never senders, subjects or content. Outbound mail is mail_queue."}, t.inboundWaiting)
	}
	if t.Files != nil {
		add(t, s, &mcp.Tool{Name: "files_spaces", Annotations: ro,
			Description: "The file app's project spaces: name, size limit and use, members with their roles (viewer, editor, manager), and whether you manage it. Never file contents."}, t.filesSpaces)
	}
	if len(t.CertHosts) > 0 {
		add(t, s, &mcp.Tool{Name: "ops_certs", Annotations: ro,
			Description: "TLS certificates of the instance's public sites: expiry and days left, soonest first; broken ones first."}, t.certs)
	}
	const asks = " The admin is asked in their app first; nothing changes without their yes."
	w := &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}
	d := &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}
	if t.MailWrite != nil && t.Ask != nil {
		add(t, s, &mcp.Tool{Name: "mail_group_member_add", Annotations: w,
			Description: "Add a person to a shared mailbox (e.g. contact@): they read it and can send as it." + asks}, t.memberAdd)
		add(t, s, &mcp.Tool{Name: "mail_group_member_remove", Annotations: d,
			Description: "Remove a person from a shared mailbox: they lose access to it and its mail (the mailbox and mail stay). Never its last member." + asks}, t.memberRemove)
		if t.UserDomain != "" && t.MailGroupCreate {
			add(t, s, &mcp.Tool{Name: "mail_group_create", Annotations: w,
				Description: "Create a new shared mailbox (e.g. sales@) with a sender name and its first members, who read it and can send as it. Refused for addresses in use, reserved names and people's login names. It can't be deleted or renamed here." + asks}, t.groupCreateMail)
		}
		add(t, s, &mcp.Tool{Name: "mail_quota_set", Annotations: w,
			Description: "Set a mailbox's size limit (e.g. 5 GB, or 'no limit'); never below what it already uses." + asks}, t.quotaSet)
	}
	if t.Replay != nil && t.Ask != nil {
		add(t, s, &mcp.Tool{Name: "mail_inbound_replay", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(true)},
			Description: "After a mail server outage, once it's up again: deliver the inbound mail waiting in AWS (mail_inbound_waiting) to the mail server. One run takes up to a minute; when more are waiting it says so: run it again. Mail the server refuses (e.g. an unknown address) stays waiting. Counts only, never senders, subjects or content." + asks}, t.inboundReplay)
	}
	if t.Files != nil && t.Ask != nil {
		add(t, s, &mcp.Tool{Name: "files_space_create", Annotations: w,
			Description: "Create a project space in the file app with a manager (a person who has logged in to the file app once); you stay a manager too. Optional size limit." + asks}, t.spaceCreate)
		add(t, s, &mcp.Tool{Name: "files_space_member_add", Annotations: w,
			Description: "Give a person or a group access to a project space you manage: viewer, editor or manager." + asks}, t.spaceMemberAdd)
		add(t, s, &mcp.Tool{Name: "files_space_member_remove", Annotations: d,
			Description: "Take a person or a group out of a project space you manage: they lose access to all its files (the files stay). Never the last manager, never yourself." + asks}, t.spaceMemberRemove)
		add(t, s, &mcp.Tool{Name: "files_space_member_role", Annotations: w,
			Description: "Change a member's role in a project space you manage (viewer, editor, manager). Never the last manager." + asks}, t.spaceMemberRole)
		add(t, s, &mcp.Tool{Name: "files_space_quota", Annotations: w,
			Description: "Set a project space's size limit (GB); never below what it uses." + asks}, t.spaceQuota)
	}
	if t.Write == nil || t.Ask == nil {
		return
	}
	if t.UserDomain != "" {
		add(t, s, &mcp.Tool{Name: "admin_invite", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(true)},
			Description: "Invite a new person: creates their login (group sgnl_invited only: no app yet) and emails a set-up link (password + passkey) to an address they can read now, usually a personal one. Afterwards: admin_finish_invite. Their company mailbox isn't created here." + t.inviteNoMail() + asks}, t.invite)
		add(t, s, &mcp.Tool{Name: "admin_finish_invite", Annotations: w,
			Description: "End an invitation once the person has set a password and a passkey: sets their company address and gives them sgnl_users (all apps) plus the groups named." + asks}, t.finishInvite)
	}
	add(t, s, &mcp.Tool{Name: "admin_group_add", Annotations: w,
		Description: "Add a person to groups; the admin sees what each group opens." + asks}, t.groupAdd)
	add(t, s, &mcp.Tool{Name: "admin_group_remove", Annotations: d,
		Description: "Remove a person from groups; the admin sees what they lose. You can't remove yourself from the admin group or sgnl_users." + asks}, t.groupRemove)
	add(t, s, &mcp.Tool{Name: "admin_group_create", Annotations: w,
		Description: "Create a new, empty group." + asks}, t.groupCreate)
	add(t, s, &mcp.Tool{Name: "admin_setup_email", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(true)},
		Description: "Email a person a set-up link to their address on file, to set a new password and register a passkey (e.g. a lost passkey)." + asks}, t.setupEmail)
	add(t, s, &mcp.Tool{Name: "admin_logout", Annotations: d,
		Description: "End all of a person's login sessions and app tokens now (they can log in again). Not yourself." + asks}, t.logout)
	add(t, s, &mcp.Tool{Name: "admin_disable", Annotations: d,
		Description: "Disable a person's account: they lose every login now (every session and token of the login server ends" + t.disableStays() + "); nothing is deleted. The admin must type the username to confirm. Not yourself." + asks}, t.disable)
	add(t, s, &mcp.Tool{Name: "admin_enable", Annotations: w,
		Description: "Enable a disabled account again." + asks}, t.enable)
	add(t, s, &mcp.Tool{Name: "admin_suspend", Annotations: d,
		Description: "Suspend a person everywhere, reversibly (sabbatical, suspected compromise): " + t.suspendPlaces() + ". Nothing is deleted. Each system is read first and only changed if needed; the result lists each with ✓ or ✗." + t.skippedNote() + " The admin must type the username to confirm. Not yourself." + asks}, t.suspend)
	add(t, s, &mcp.Tool{Name: "admin_resume", Annotations: w,
		Description: "Give a suspended person their access back in the same " + t.resumePlaces() + "." + asks}, t.resume)
	if t.News != nil || t.Vault != nil {
		add(t, s, &mcp.Tool{Name: "admin_sync", Annotations: d,
			Description: "Match the other apps' accounts to the login server." + t.syncWhat() + " Default: a dry run listing the changes; apply=true makes them after the admin confirms the list (types the group name when " + t.syncTyped() + ")." + t.syncOne() + " Admin changes to people and groups run the adding part by themselves." + asks}, t.sync)
	}
}

// syncTyped: when admin_sync's confirmation asks for the group name.
func (t *Tools) syncTyped() string {
	if t.Vault != nil {
		return "people are removed from the vault, or the login server lists far fewer people"
	}
	return "the login server lists far fewer people"
}

// syncOne: the app argument, only when there are two to choose from.
func (t *Tools) syncOne() string {
	if t.News != nil && t.Vault != nil {
		return " app: newsletter or vault for one only."
	}
	return ""
}

// syncWhat: what admin_sync matches, configured apps only.
func (t *Tools) syncWhat() string {
	s := ""
	if t.News != nil {
		s += " Newsletter (listmonk): everyone in " + t.syncGroup() + " gets an account (matched by email, password login off), its status follows their login, and accounts of people no longer in the group are disabled (never deleted; API users never touched)."
	}
	if t.Vault != nil {
		s += " Password manager: members and the managed groups are set from the login server's groups (new people invited by email, disabled logins revoked, synced people in none of the groups removed; people invited by hand and owners stay); an owner still confirms new members and sets collections in the vault."
	}
	return s
}

// offboardingWhat: admin_offboarding's description, present apps only.
func (t *Tools) offboardingWhat() string {
	if len(t.absentList()) == 0 {
		return "What does a person still have? A read-only checklist for offboarding: login account, groups, sessions and credentials; mailbox, whether mail logins are allowed, shared mailboxes; file-app account and project spaces (flags spaces where they're the only manager); their recent use of SGNL MCP. Each section says found, checked and nothing, or NOT CHECKED (with why and how to check instead); Forgejo when the gateway has its key; systems the gateway can't see (Vaultwarden, listmonk, app passwords, mail filters) are always NOT CHECKED. Changes nothing."
	}
	p := []string{"login account, groups, sessions and credentials"}
	if t.has(AppMail) {
		p = append(p, "mailbox, whether mail logins are allowed, shared mailboxes")
	}
	if t.has(AppFiles) {
		p = append(p, "file-app account and project spaces (flags spaces where they're the only manager)")
	}
	p = append(p, "their recent use of SGNL MCP")
	var blind []string
	if t.has(AppVault) {
		blind = append(blind, "Vaultwarden")
	}
	if t.has(AppNews) {
		blind = append(blind, "listmonk")
	}
	if t.has(AppMail) {
		blind = append(blind, "app passwords", "mail filters")
	}
	s := "What does a person still have? A read-only checklist for offboarding: " + strings.Join(p, "; ") + ". Each section says found, checked and nothing, or NOT CHECKED (with why and how to check instead)"
	if t.has(AppForgejo) {
		s += "; Forgejo when the gateway has its key"
	}
	if len(blind) > 0 {
		s += "; systems the gateway can't see (" + strings.Join(blind, ", ") + ") are always NOT CHECKED"
	}
	return s + "." + t.skippedNote() + " Changes nothing."
}

// inviteNoMail: without a mail server here, the company address is a
// mailbox elsewhere that may already be readable.
func (t *Tools) inviteNoMail() string {
	if t.has(AppMail) {
		return ""
	}
	return " No mail server on this instance: the company's mail is hosted elsewhere, so their company address is fine for the link if their mailbox there already exists."
}

// skippedNote: in descriptions, the apps not on this instance.
func (t *Tools) skippedNote() string {
	if a := t.absentList(); len(a) > 0 {
		return " Not on this instance, so skipped: " + joinAnd(a) + "."
	}
	return ""
}

func (t *Tools) disableStays() string {
	if a := t.tokenApps(); len(a) > 0 {
		return "; app passwords in " + joinAnd(a) + " stay: admin_suspend stops those too"
	}
	return ""
}

// suspendPlaces, resumePlaces: the systems admin_suspend changes.
func (t *Tools) suspendPlaces() string {
	p := []string{"the login server (account disabled, every session and token ends)"}
	if t.has(AppMail) {
		p = append(p, "mail logins incl. app passwords (mail keeps arriving)")
	}
	if t.has(AppForgejo) {
		p = append(p, "Forgejo (web and git tokens)")
	}
	if t.has(AppFiles) {
		p = append(p, "the file app (apps and app tokens)")
	}
	return strings.Join(p, ", ")
}

func (t *Tools) resumePlaces() string {
	p := []string{"login server"}
	if t.has(AppMail) {
		p = append(p, "mail logins")
	}
	if t.has(AppForgejo) {
		p = append(p, "Forgejo")
	}
	if t.has(AppFiles) {
		p = append(p, "file app")
	}
	if len(p) == 1 {
		return "place (the login server)"
	}
	return numWord[len(p)] + " places (" + strings.Join(p, ", ") + ")"
}

func ptr[T any](v T) *T { return &v }

// add: every admin tool only for members of an admin group, as the login
// server has them now (not as their login says), each call logged.
func add[In, Out any](t *Tools, s *mcp.Server, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		start := time.Now()
		if req != nil && req.Extra != nil {
			ctx = auth.WithRequest(ctx, req.Extra.TokenInfo)
		}
		cur, ok := auth.Current(ctx)
		who := cur.Username
		login, _ := auth.Person(ctx)
		if !ok {
			who = login.Username
		}
		aw := audit.Who{Username: who, Sub: login.Sub, Client: login.Client()}
		if req != nil && req.Session != nil {
			aw.Session = req.Session.ID()
		}
		if req != nil && req.Extra != nil {
			aw.IP = audit.IPFrom(req.Extra.Header)
		}
		l := slog.With("admin_tool", tool.Name, "user", who, "args", fmt.Sprint(in))
		if !ok {
			l.Warn("admin call refused", "outcome", "not checkable")
			t.Audit.Refused(ctx, audit.Admin, tool.Name, aw, "not checkable")
			return nil, zero, fmt.Errorf("couldn't check with the login server whether you're an admin: try again in a moment")
		}
		if !slices.ContainsFunc(t.admins(), func(g string) bool { return slices.Contains(cur.Groups, g) }) {
			l.Warn("admin call refused", "outcome", "not an admin")
			t.Audit.Refused(ctx, audit.Admin, tool.Name, aw, "not an admin")
			return nil, zero, fmt.Errorf("these tools are for admins only")
		}
		readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		ctx, rec, aerr := t.Audit.Begin(ctx, audit.Admin, tool.Name, readOnly, aw, in)
		if aerr != nil {
			l.Error("admin call refused", "outcome", "not auditable", "error", aerr.Error())
			return nil, zero, aerr
		}
		ctx, cancel := context.WithTimeout(ctx, timeoutFor(tool.Name))
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				rec.Done(ctx, "panic", fmt.Sprint(p), nil)
				panic(p)
			}
		}()
		res, out, err := h(ctx, req, in)
		outcome := "ok"
		switch {
		case errors.Is(err, errDecl):
			outcome = "declined"
		case err != nil:
			outcome = "error"
		case res != nil && len(res.InputRequests) > 0:
			outcome = "asked"
		}
		et := ""
		if err != nil {
			et = err.Error()
		}
		rec.Done(ctx, outcome, et, out)
		l = l.With("ms", time.Since(start).Milliseconds())
		switch {
		case errors.Is(err, errDecl):
			l.Info("admin call", "outcome", "declined")
		case err != nil:
			l.Warn("admin call", "outcome", "error", "error", err.Error())
		case res != nil && len(res.InputRequests) > 0:
			l.Info("admin call", "outcome", "asked")
		default:
			l.Info("admin call", "outcome", "ok")
		}
		return res, out, err
	})
}

func (t *Tools) admins() []string {
	if len(t.Admins) == 0 {
		return []string{"admins"}
	}
	return t.Admins
}

// ---- users

type User struct {
	Username    string   `json:"username"`
	Email       string   `json:"email,omitempty"`
	Name        string   `json:"name,omitempty"`
	Groups      []string `json:"groups"`
	Disabled    bool     `json:"disabled,omitempty"`
	Credentials []string `json:"credentials,omitempty" jsonschema:"kinds of credentials (password, webauthn = passkey, totp = one-time codes)"`
	Sessions    *int     `json:"sessions,omitempty" jsonschema:"login (portal) sessions"`
	Created     string   `json:"created,omitempty"`
	Updated     string   `json:"updated,omitempty"`
}

type apiUser struct {
	Username    string   `json:"username"`
	Email       string   `json:"email"`
	DisplayName string   `json:"display_name"`
	Groups      []string `json:"groups"`
	Disabled    bool     `json:"disabled"`
	Credentials []string `json:"credentials"`
	Sessions    *int     `json:"sessions"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

func (u apiUser) out(detail bool) User {
	g := slices.Sorted(slices.Values(u.Groups))
	if g == nil {
		g = []string{}
	}
	o := User{Username: u.Username, Email: u.Email, Name: u.DisplayName, Groups: g, Disabled: u.Disabled}
	if detail {
		o.Credentials, o.Sessions, o.Created, o.Updated = slices.Sorted(slices.Values(u.Credentials)), u.Sessions, u.CreatedAt, u.UpdatedAt
	}
	return o
}

type UsersOut struct {
	Users []User `json:"users"`
	Count int    `json:"count"`
}

func (t *Tools) allUsers(ctx context.Context) ([]apiUser, error) {
	var all []apiUser
	for page := 0; page < 20; page++ { // up to 10 000 accounts
		var r struct{ Users []apiUser }
		if err := t.API.get(ctx, "/users", url.Values{"limit": {"500"}, "page": {strconv.Itoa(page)}}, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Users...)
		if len(r.Users) < 500 {
			break
		}
	}
	return all, nil
}

func (t *Tools) users(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, UsersOut, error) {
	all, err := t.allUsers(ctx)
	if err != nil {
		return nil, UsersOut{}, err
	}
	out := UsersOut{Users: []User{}}
	for _, u := range all {
		out.Users = append(out.Users, u.out(false))
	}
	slices.SortFunc(out.Users, func(a, b User) int { return strings.Compare(a.Username, b.Username) })
	out.Count = len(out.Users)
	return nil, out, nil
}

type UserIn struct {
	Username string `json:"username" jsonschema:"the person's username"`
}

func (t *Tools) user(ctx context.Context, _ *mcp.CallToolRequest, in UserIn) (*mcp.CallToolResult, User, error) {
	if strings.TrimSpace(in.Username) == "" {
		return nil, User{}, fmt.Errorf("username is required")
	}
	var u apiUser
	if err := t.API.get(ctx, "/users/"+url.PathEscape(in.Username), nil, &u); err != nil {
		if errors.Is(err, errNotFound) {
			return nil, User{}, fmt.Errorf("no account %q", in.Username)
		}
		return nil, User{}, err
	}
	return nil, u.out(true), nil
}

// ---- groups

type Group struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

type GroupsOut struct {
	Groups []Group `json:"groups"`
}

func (t *Tools) groups(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, GroupsOut, error) {
	var r struct {
		Groups []struct {
			Name string `json:"name"`
		}
	}
	if err := t.API.get(ctx, "/groups", nil, &r); err != nil {
		return nil, GroupsOut{}, err
	}
	// Members from the user list (one call, not one per group).
	all, err := t.allUsers(ctx)
	if err != nil {
		return nil, GroupsOut{}, err
	}
	members := map[string][]string{}
	for _, u := range all {
		for _, g := range u.Groups {
			members[g] = append(members[g], u.Username)
		}
	}
	out := GroupsOut{Groups: []Group{}}
	for _, g := range r.Groups {
		m := slices.Sorted(slices.Values(members[g.Name]))
		if m == nil {
			m = []string{}
		}
		out.Groups = append(out.Groups, Group{g.Name, m})
	}
	slices.SortFunc(out.Groups, func(a, b Group) int { return strings.Compare(a.Name, b.Name) })
	return nil, out, nil
}

// ---- events and audit

type LogIn struct {
	Username string `json:"username,omitempty" jsonschema:"only this person"`
	Limit    int    `json:"limit,omitempty" jsonschema:"how many (default 20, at most 100)"`
}

func (in LogIn) query() url.Values {
	if in.Limit < 1 || in.Limit > 100 {
		in.Limit = 20
	}
	q := url.Values{"limit": {strconv.Itoa(in.Limit)}}
	if in.Username != "" {
		q.Set("username", in.Username)
	}
	return q
}

type Event struct {
	Time       string `json:"time"`
	Username   string `json:"username"`
	Type       string `json:"type" jsonschema:"1FA = password, 2FA = second factor"`
	Successful bool   `json:"successful"`
	Banned     bool   `json:"banned,omitempty"`
	RemoteIP   string `json:"remote_ip,omitempty"`
}

type EventsOut struct {
	Events []Event `json:"events"`
}

func (t *Tools) events(ctx context.Context, _ *mcp.CallToolRequest, in LogIn) (*mcp.CallToolResult, EventsOut, error) {
	var r struct {
		Events []Event `json:"events"`
	}
	if err := t.API.get(ctx, "/events", in.query(), &r); err != nil {
		return nil, EventsOut{}, err
	}
	if r.Events == nil {
		r.Events = []Event{}
	}
	return nil, EventsOut{r.Events}, nil
}

type Change struct {
	Time     string         `json:"time"`
	Actor    string         `json:"actor" jsonschema:"who changed it: client:<id> or cli:<user>"`
	Action   string         `json:"action"`
	Username string         `json:"username,omitempty"`
	Group    string         `json:"group,omitempty"`
	Details  map[string]any `json:"details,omitempty"`
}

type AuditOut struct {
	Changes []Change `json:"changes"`
}

func (t *Tools) audit(ctx context.Context, _ *mcp.CallToolRequest, in LogIn) (*mcp.CallToolResult, AuditOut, error) {
	var r struct {
		Entries []Change `json:"entries"`
	}
	if err := t.API.get(ctx, "/audit", in.query(), &r); err != nil {
		return nil, AuditOut{}, err
	}
	if r.Entries == nil {
		r.Entries = []Change{}
	}
	return nil, AuditOut{r.Entries}, nil
}
