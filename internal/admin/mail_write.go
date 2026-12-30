package admin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/igorski89/sgnl-mcp/internal/textx"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Mail admin changes: who is in a shared mailbox, a mailbox's size limit. The live mail server is the
// record for these (the instance's plan in git keeps only which accounts
// and groups exist). Through a separate key (Tools.MailWrite) so changes
// can be switched off alone; each change is one x:Account/set with one
// update of memberGroupIds or quotas, written whole: the server's
// current value with this one change, bound to what the admin was shown.
// Never: creating or deleting accounts, groups or mail; aliases; machine
// accounts.

// The only properties an update may carry. Never aliases: with the
// instance's login directory an alias decides whose account a login lands
// in (an alias like newhire@ on an admin's account would put the new hire
// into it), so aliases are changed only by the operator, on the server.
var setProps = []string{"memberGroupIds", "quotas", "permissions"}

// Mail logins on and off (admin_suspend / admin_resume): an account's
// permissions are only ever set to one of these, whole and alone (the mail
// server's fork exempts exactly these two, on plain users, from its grant
// check).
var (
	permsActive    = map[string]any{"@type": "Inherit"}
	permsSuspended = map[string]any{"@type": "Merge", "enabledPermissions": map[string]any{}, "disabledPermissions": map[string]any{"authenticate": true}}
)

// groupFields: all a new shared mailbox (a Stalwart Group) is created
// with: no aliases, roles, permissions or quotas (the mail server's fork
// exempts exactly that from its grant check).
var groupFields = []string{"@type", "name", "domainId", "description"}

// checkCreate: x:Account/set creating exactly one Group of groupFields,
// and nothing else in the same call.
func checkCreate(c mcall) error {
	for k := range c.args {
		if k != "create" {
			return fmt.Errorf("x:Account/set: a create comes alone, not with %s", k)
		}
	}
	cr, _ := c.args["create"].(map[string]any)
	if len(cr) != 1 {
		return fmt.Errorf("x:Account/set: exactly one create")
	}
	for _, v := range cr {
		g, _ := v.(map[string]any)
		if g["@type"] != "Group" {
			return fmt.Errorf("x:Account/set: only a Group (shared mailbox) is ever created")
		}
		for k, fv := range g {
			if !slices.Contains(groupFields, k) {
				return fmt.Errorf("x:Account/set: a new group never gets %s", k)
			}
			if _, ok := fv.(string); !ok {
				return fmt.Errorf("x:Account/set: %s isn't text", k)
			}
		}
		if g["name"] == nil || g["domainId"] == nil {
			return fmt.Errorf("x:Account/set: a group needs a name and domain")
		}
	}
	return nil
}

// checkSet: x:Account/set with exactly one update of setProps, each a
// whole object of the expected shape, or checkCreate; nothing else (no
// destroy, pointer patch).
func checkSet(c mcall) error {
	if c.method != "x:Account/set" {
		return fmt.Errorf("the gateway doesn't call %s", c.method)
	}
	if _, ok := c.args["create"]; ok {
		return checkCreate(c)
	}
	for k := range c.args {
		if k != "update" {
			return fmt.Errorf("x:Account/set: %s is never sent", k)
		}
	}
	up, _ := c.args["update"].(map[string]any)
	if len(up) != 1 {
		return fmt.Errorf("x:Account/set: exactly one update")
	}
	for _, v := range up {
		patch, _ := v.(map[string]any)
		if len(patch) == 0 {
			return fmt.Errorf("x:Account/set: an empty update")
		}
		for k, pv := range patch {
			if !slices.Contains(setProps, k) {
				return fmt.Errorf("x:Account/set: %s is never changed", k)
			}
			obj, ok := pv.(map[string]any)
			if !ok {
				return fmt.Errorf("x:Account/set: %s only as a whole object", k)
			}
			if k == "permissions" {
				if len(patch) != 1 || !(reflect.DeepEqual(obj, permsActive) || reflect.DeepEqual(obj, permsSuspended)) {
					return fmt.Errorf("x:Account/set: permissions only alone, and only Inherit or suspended (authenticate off)")
				}
				continue
			}
			for ok2, ov := range obj {
				switch k {
				case "memberGroupIds":
					if ov != true {
						return fmt.Errorf("x:Account/set: memberGroupIds/%s must be true", short(ok2))
					}
				case "quotas":
					switch ov.(type) {
					case float64, int64, int, nil:
					default:
						return fmt.Errorf("x:Account/set: quota %s isn't a number", short(ok2))
					}
				}
			}
		}
	}
	return nil
}

// mailDir: the accounts (as the server has them, and as people read them).
type mailDir struct {
	raw     map[string]map[string]any // by id
	domains map[string]string         // id → name
	views   []MailAccount
}

func (t *Tools) mailDir(ctx context.Context) (*mailDir, error) {
	accts, domains, err := directory(ctx, t.MailWrite)
	if err != nil {
		return nil, err
	}
	d := &mailDir{raw: map[string]map[string]any{}, domains: domains, views: accountsFrom(accts, domains)}
	for _, a := range accts {
		d.raw[str(a, "id")] = a
	}
	return d, nil
}

// find: one account by name, address or (enabled) alias.
func (d *mailDir) find(q string) (*MailAccount, map[string]any) {
	want := strings.ToLower(strings.TrimSpace(q))
	for i, a := range d.views {
		if strings.ToLower(a.Name) == want || strings.ToLower(a.Address) == want || slices.ContainsFunc(a.Aliases, func(x string) bool { return strings.ToLower(x) == want }) {
			return &d.views[i], d.raw[a.accountID]
		}
	}
	return nil, nil
}

func objOf(a map[string]any, k string) map[string]any {
	out := map[string]any{}
	if m, ok := a[k].(map[string]any); ok {
		maps.Copy(out, m)
	}
	return out
}

// fp: what the admin was shown of an account, for binding the answer.
func fp(a map[string]any, keys ...string) string {
	h := sha256.New()
	fmt.Fprint(h, str(a, "id"), "\x00", str(a, "name"), "\x00")
	for _, k := range keys {
		b, _ := json.Marshal(a[k]) // map keys sorted
		h.Write(b)
		h.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (t *Tools) protected() []string {
	if len(t.MailProtected) == 0 {
		return []string{"mcp-gateway", "ses-relay"}
	}
	return t.MailProtected
}

// person: a person's mail account; never a machine account (protected, or
// without a login of the same name).
func (t *Tools) person(ctx context.Context, d *mailDir, q string) (*MailAccount, map[string]any, error) {
	v, raw := d.find(q)
	if v == nil {
		return nil, nil, fmt.Errorf("no mailbox %q (see mail_mailboxes)", short(q))
	}
	if v.Kind != "person" {
		return nil, nil, fmt.Errorf("%s is a shared mailbox, not a person", v.Address)
	}
	if err := t.notMachine(ctx, v); err != nil {
		return nil, nil, err
	}
	return v, raw, nil
}

func (t *Tools) notMachine(ctx context.Context, v *MailAccount) error {
	if slices.Contains(t.protected(), strings.ToLower(v.Name)) {
		return fmt.Errorf("%s is a machine account: it isn't changed here (ask whoever runs the instance)", v.Name)
	}
	if v.Kind == "person" {
		if _, err := t.lookup(ctx, v.Name); err != nil {
			if strings.HasPrefix(err.Error(), "no account") || strings.Contains(err.Error(), "isn't valid") {
				return fmt.Errorf("%s has no login account, so it's likely a machine account: it isn't changed here (ask whoever runs the instance)", v.Name)
			}
			return err
		}
	}
	return nil
}

func (t *Tools) shared(d *mailDir, q string) (*MailAccount, error) {
	v, _ := d.find(q)
	if v == nil {
		return nil, fmt.Errorf("no mailbox %q (see mail_mailboxes)", short(q))
	}
	if v.Kind != "shared" {
		return nil, fmt.Errorf("%s is a person's mailbox, not a shared one", v.Address)
	}
	return v, nil
}

// setAccount: one update, refused unless the server reports it done.
func (t *Tools) setAccount(ctx context.Context, id string, patch map[string]any) error {
	r, err := t.MailWrite.call(ctx, mcall{"x:Account/set", map[string]any{"update": map[string]any{id: patch}}})
	if err != nil {
		return err
	}
	if len(r) == 1 {
		if up, ok := r[0]["updated"].(map[string]any); ok {
			if _, ok := up[id]; ok {
				return nil
			}
		}
		if nu, ok := r[0]["notUpdated"].(map[string]any); ok {
			if e, ok := nu[id].(map[string]any); ok {
				d, _ := e["description"].(string)
				if r := []rune(textx.StripHidden(d)); len(r) > 400 {
					d = string(r[:400]) + "…"
				}
				return fmt.Errorf("the mail server refused the change: %s %s", str(e, "type"), strings.Map(func(r rune) rune {
					if unicode.IsControl(r) {
						return ' '
					}
					return r
				}, d))
			}
		}
	}
	return fmt.Errorf("the mail server didn't confirm the change: check with mail_mailbox")
}

// afterChange: the account as the server has it now.
func (t *Tools) afterChange(ctx context.Context, name string) MailAccount {
	d, err := t.mailDir(ctx)
	if err != nil {
		return MailAccount{Name: name}
	}
	if v, _ := d.find(name); v != nil {
		return *v
	}
	return MailAccount{Name: name}
}

type MailChangeOut struct {
	Done    string      `json:"done"`
	Mailbox MailAccount `json:"mailbox" jsonschema:"the changed mailbox as the server has it now"`
	Note    string      `json:"note,omitempty"`
}

func (t *Tools) askMail(ctx context.Context, req *mcp.CallToolRequest, q, bind string) (*mcp.CallToolResult, error) {
	res, ok, err := t.Ask.Ask(ctx, req, confirm.Lines(q), bind)
	if err != nil || res != nil {
		return res, err
	}
	if !ok {
		return nil, errDecl
	}
	return nil, nil
}

func memberList(v *MailAccount) string {
	if len(v.Members) == 0 {
		return "nobody"
	}
	return strings.Join(v.Members, ", ")
}

// ---- mail_group_member_add / _remove

type MemberIn struct {
	Mailbox string `json:"mailbox" jsonschema:"the shared mailbox: name or address, e.g. contact@…"`
	Person  string `json:"person" jsonschema:"the person: username or address"`
}

func (t *Tools) memberChange(ctx context.Context, req *mcp.CallToolRequest, in MemberIn, add bool) (*mcp.CallToolResult, MailChangeOut, error) {
	d, err := t.mailDir(ctx)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	g, err := t.shared(d, in.Mailbox)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	p, raw, err := t.person(ctx, d, in.Person)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	in_ := slices.Contains(g.Members, p.Name)
	gids := objOf(raw, "memberGroupIds")
	var q, done string
	if add {
		if in_ {
			return nil, MailChangeOut{}, fmt.Errorf("%s is already in %s", p.Name, g.Address)
		}
		gids[g.accountID] = true
		q = fmt.Sprintf("Add %s to %s: they read and can send as %s?\n\nMembers now: %s.", p.Name, g.Address, g.Address, memberList(g))
		done = "added"
	} else {
		if !in_ {
			return nil, MailChangeOut{}, fmt.Errorf("%s isn't in %s", p.Name, g.Address)
		}
		if len(g.Members) <= 1 {
			return nil, MailChangeOut{}, fmt.Errorf("%s is the last member of %s: add someone else first, or nobody would read it", p.Name, g.Address)
		}
		delete(gids, g.accountID)
		left := slices.DeleteFunc(slices.Clone(g.Members), func(m string) bool { return m == p.Name })
		q = fmt.Sprintf("Remove %s from %s: they lose access to %s and its mail?\n\nMembers left: %s. The mailbox and its mail stay; they can be added again.", p.Name, g.Address, g.Address, strings.Join(left, ", "))
		done = "removed"
	}
	if res, err := t.askMail(ctx, req, q, fp(raw, "memberGroupIds")+"|"+g.accountID+"|"+strings.Join(g.Members, ",")); err != nil || res != nil {
		return res, MailChangeOut{}, err
	}
	if err := t.setAccount(ctx, str(raw, "id"), map[string]any{"memberGroupIds": gids}); err != nil {
		return nil, MailChangeOut{}, err
	}
	return nil, MailChangeOut{Done: done + " " + p.Name, Mailbox: t.afterChange(ctx, g.Name),
		Note: "Done with the admin's confirmation. Mail apps show the change at their next refresh."}, nil
}

func (t *Tools) memberAdd(ctx context.Context, req *mcp.CallToolRequest, in MemberIn) (*mcp.CallToolResult, MailChangeOut, error) {
	return t.memberChange(ctx, req, in, true)
}

func (t *Tools) memberRemove(ctx context.Context, req *mcp.CallToolRequest, in MemberIn) (*mcp.CallToolResult, MailChangeOut, error) {
	return t.memberChange(ctx, req, in, false)
}

// ---- mail_quota_set

type QuotaIn struct {
	Mailbox string `json:"mailbox" jsonschema:"a person's or shared mailbox: name or address"`
	Limit   string `json:"limit" jsonschema:"the new size limit, e.g. 500 MB, 5 GB, or 'no limit'"`
}

var reSize = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*(mb|mib|gb|gib|tb|tib)$`)

// parseLimit: bytes (binary units, as mail_mailbox shows them); 0 = no limit.
func parseLimit(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "no limit", "none", "unlimited", "0":
		return 0, nil
	}
	m := reSize.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("limit %q: give a size like 500 MB or 5 GB, or 'no limit'", short(s))
	}
	f, _ := strconv.ParseFloat(m[1], 64)
	unit := map[byte]float64{'m': 1 << 20, 'g': 1 << 30, 't': 1 << 40}[m[2][0]]
	b := int64(math.Round(f * unit))
	if b < 10<<20 || b > 10<<40 {
		return 0, fmt.Errorf("limit: between 10 MB and 10 TB, or 'no limit'")
	}
	return b, nil
}

func sizeText(b float64) string {
	switch {
	case b >= 1<<30:
		return strconv.FormatFloat(round(b/(1<<30), 1), 'f', -1, 64) + " GB"
	default:
		return strconv.FormatFloat(round(b/(1<<20), 1), 'f', -1, 64) + " MB"
	}
}

func (t *Tools) quotaSet(ctx context.Context, req *mcp.CallToolRequest, in QuotaIn) (*mcp.CallToolResult, MailChangeOut, error) {
	b, err := parseLimit(in.Limit)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	d, err := t.mailDir(ctx)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	v, raw := d.find(in.Mailbox)
	if v == nil {
		return nil, MailChangeOut{}, fmt.Errorf("no mailbox %q (see mail_mailboxes)", short(in.Mailbox))
	}
	if err := t.notMachine(ctx, v); err != nil {
		return nil, MailChangeOut{}, err
	}
	used, _ := raw["usedDiskQuota"].(float64)
	if b > 0 && float64(b) < used {
		return nil, MailChangeOut{}, fmt.Errorf("%s already uses %s, more than %s: new mail would bounce. Choose a larger limit", v.Address, sizeText(used), sizeText(float64(b)))
	}
	qs := objOf(raw, "quotas")
	now := "no limit"
	if cur, _ := qs["maxDiskQuota"].(float64); cur > 0 {
		now = sizeText(cur)
	}
	want := "no limit"
	if b > 0 {
		want = sizeText(float64(b))
	}
	if want == now {
		return nil, MailChangeOut{}, fmt.Errorf("%s's limit is already %s", v.Address, now)
	}
	if b > 0 {
		qs["maxDiskQuota"] = b
	} else {
		delete(qs, "maxDiskQuota") // no limit: no key (the server keeps 0 as a 0-byte cap)
	}
	q := fmt.Sprintf("Set the size limit of %s to %s (now %s)?\n\nIt uses %s. When it's full, new mail to it bounces.", v.Address, want, now, sizeText(used))
	if b == 0 {
		q = fmt.Sprintf("Set the size limit of %s to no limit (now %s)?\n\nIt uses %s; it can then grow until the server's disk is full.", v.Address, now, sizeText(used))
	}
	if res, err := t.askMail(ctx, req, q, fp(raw, "quotas")+"|"+strconv.FormatInt(b, 10)); err != nil || res != nil {
		return res, MailChangeOut{}, err
	}
	if err := t.setAccount(ctx, str(raw, "id"), map[string]any{"quotas": qs}); err != nil {
		return nil, MailChangeOut{}, err
	}
	return nil, MailChangeOut{Done: "limit set to " + want, Mailbox: t.afterChange(ctx, v.Name), Note: "Done with the admin's confirmation."}, nil
}

// ---- mail_group_create: a new shared mailbox, with its first members.

type MailGroupCreateIn struct {
	Name       string   `json:"name" jsonschema:"the address before @, e.g. sales (the domain is the company's)"`
	SenderName string   `json:"sender_name" jsonschema:"the name recipients see on mail sent as it, e.g. ACME Sales"`
	Members    []string `json:"members" jsonschema:"people who read it and send as it: usernames or addresses (1-20)"`
}

// reserved: addresses mail systems and people expect to mean something.
var reserved = []string{"postmaster", "abuse", "hostmaster", "webmaster", "mailer-daemon", "noreply", "no-reply", "root", "security", "support-noreply"}

// taken: who already receives mail at addr (account names and addresses,
// every alias, enabled or not), "" if nobody.
func (d *mailDir) taken(addr string) string {
	addr = strings.ToLower(addr)
	for _, a := range d.raw {
		dn := d.domains[str(a, "domainId")]
		if strings.ToLower(str(a, "emailAddress")) == addr || strings.ToLower(str(a, "name")+"@"+dn) == addr {
			return str(a, "name")
		}
		var als []any
		switch x := a["aliases"].(type) {
		case []any:
			als = x
		case map[string]any:
			for _, v := range x {
				als = append(als, v)
			}
		}
		for _, x := range als {
			al, _ := x.(map[string]any)
			ad := d.domains[str(al, "domainId")]
			if ad == "" {
				ad = dn
			}
			n := strings.ToLower(str(al, "name"))
			if n+"@"+strings.ToLower(ad) == addr || n == addr {
				return str(a, "name")
			}
		}
	}
	return ""
}

func (t *Tools) groupCreateMail(ctx context.Context, req *mcp.CallToolRequest, in MailGroupCreateIn) (*mcp.CallToolResult, MailChangeOut, error) {
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if err := validName("name", name); err != nil {
		return nil, MailChangeOut{}, err
	}
	if slices.Contains(reserved, name) || strings.HasPrefix(name, "admin") || slices.Contains(t.protected(), name) {
		return nil, MailChangeOut{}, fmt.Errorf("%s@ is reserved: choose another name", name)
	}
	sender, err := plain("sender_name", in.SenderName, 60)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	if len(in.Members) < 1 || len(in.Members) > 20 {
		return nil, MailChangeOut{}, fmt.Errorf("members: 1 to 20 people (someone has to read it)")
	}
	// A login of that name (even without a mailbox yet, even invited or
	// disabled): a group would block their mail login.
	if _, err := t.lookup(ctx, name); err == nil {
		return nil, MailChangeOut{}, fmt.Errorf("%s is someone's login name: a shared mailbox of that name would block their mail", name)
	} else if !strings.HasPrefix(err.Error(), "no account") {
		return nil, MailChangeOut{}, err
	}
	d, err := t.mailDir(ctx)
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	dom := strings.ToLower(t.UserDomain)
	did := ""
	for id, n := range d.domains {
		if strings.EqualFold(n, dom) {
			did = id
		}
	}
	if did == "" {
		return nil, MailChangeOut{}, fmt.Errorf("the mail server has no domain %s", dom)
	}
	addr := name + "@" + dom
	if who := d.taken(addr); who != "" {
		return nil, MailChangeOut{}, fmt.Errorf("%s is already in use (by %s)", addr, who)
	}
	var people []*MailAccount
	var raws []map[string]any
	for _, m := range in.Members {
		p, raw, err := t.person(ctx, d, m)
		if err != nil {
			return nil, MailChangeOut{}, err
		}
		if slices.ContainsFunc(people, func(x *MailAccount) bool { return x.Name == p.Name }) {
			continue
		}
		people = append(people, p)
		raws = append(raws, raw)
	}
	names := make([]string, len(people))
	bind := addr + "|" + sender
	for i, p := range people {
		names[i] = p.Name
		bind += "|" + fp(raws[i], "memberGroupIds")
	}
	q := fmt.Sprintf("Create the shared mailbox %s (%q) with members %s: they read it and can send as %s?", addr, sender, strings.Join(names, ", "), addr)
	if ca := t.catchAll(ctx, did); ca != "" && !strings.EqualFold(ca, addr) {
		q += fmt.Sprintf("\n\nMail to %s now lands in %s (the catch-all); afterwards it lands in the new mailbox.", addr, ca)
		bind += "|" + ca
	}
	q += "\n\nIt can't be deleted or renamed here."
	if res, err := t.askMail(ctx, req, q, bind); err != nil || res != nil {
		return res, MailChangeOut{}, err
	}
	r, err := t.MailWrite.call(ctx, mcall{"x:Account/set", map[string]any{"create": map[string]any{"g": map[string]any{
		"@type": "Group", "name": name, "domainId": did, "description": sender}}}})
	if err != nil {
		return nil, MailChangeOut{}, err
	}
	gid := ""
	if len(r) == 1 {
		if c, ok := r[0]["created"].(map[string]any); ok {
			if g, ok := c["g"].(map[string]any); ok {
				gid = str(g, "id")
			}
		}
		if nc, ok := r[0]["notCreated"].(map[string]any); ok {
			if e, ok := nc["g"].(map[string]any); ok {
				return nil, MailChangeOut{}, fmt.Errorf("the mail server refused to create it: %s %s", str(e, "type"), str(e, "description"))
			}
		}
	}
	if gid == "" {
		return nil, MailChangeOut{}, fmt.Errorf("the mail server didn't confirm the new mailbox: check with mail_mailboxes")
	}
	done := []string{"created " + addr}
	for i, p := range people {
		gids := objOf(raws[i], "memberGroupIds")
		gids[gid] = true
		if err := t.setAccount(ctx, str(raws[i], "id"), map[string]any{"memberGroupIds": gids}); err != nil {
			return nil, MailChangeOut{}, partial(done, fmt.Errorf("adding %s: %w", p.Name, err))
		}
		done = append(done, "added "+p.Name)
	}
	return nil, MailChangeOut{Done: strings.Join(done, "; "), Mailbox: t.afterChange(ctx, name),
		Note: "Created with the admin's confirmation. It lives on the mail server only (not in the instance's mail plan). Members see it in their mail app at the next refresh."}, nil
}

// catchAll: the domain's catch-all address, if any.
func (t *Tools) catchAll(ctx context.Context, did string) string {
	r, err := t.MailWrite.call(ctx, mcall{"x:Domain/get", map[string]any{"ids": []string{did}, "properties": []string{"id", "name", "catchAllAddress"}}})
	if err != nil || len(r) != 1 {
		return ""
	}
	for _, d := range list(r[0]) {
		return str(d, "catchAllAddress")
	}
	return ""
}
