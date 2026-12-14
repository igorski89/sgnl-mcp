package admin

import "strings"

// The instance's apps besides the login server. An instance may run
// without some of them (e.g. "keep your existing mail": no mail server);
// main tells the admin tools which, from the URLs it was given.
const (
	AppMail    = "mail"
	AppFiles   = "files"
	AppForgejo = "forgejo"
	AppVault   = "vault"
	AppNews    = "newsletter"
)

// Absent: the reason, for each app that isn't on this instance (or isn't
// set up yet), e.g. NoApp(AppMail). Suspend, resume and offboarding skip
// those, saying so; they don't count as failed or unchecked.
func NoApp(app string) string {
	switch app {
	case AppMail:
		return "no mail server on this instance"
	case AppFiles:
		return "no file app on this instance (the gateway has no SGNL_MCP_OPENCLOUD_URL)"
	case AppForgejo:
		return "no Forgejo on this instance (the gateway has no SGNL_MCP_FORGEJO_URL)"
	case AppVault:
		return "no password manager on this instance (the gateway has no SGNL_MCP_VAULT_URL)"
	case AppNews:
		return "no newsletter app on this instance (the gateway has no SGNL_MCP_NEWSLETTER_URL)"
	}
	return "not on this instance"
}

// VaultNotSetUp: the vault runs, but its organisation (and so its API
// key) doesn't exist yet.
const VaultNotSetUp = "the password manager isn't set up yet: an owner creates the organisation after the first login, then its API key is stored for the gateway"

// absent: why app is skipped; "" if it's there.
func (t *Tools) absent(app string) string { return t.Absent[app] }

func (t *Tools) has(app string) bool { return t.Absent[app] == "" }

// absentList: the absent apps' short names, for descriptions.
func (t *Tools) absentList() []string {
	var out []string
	for _, a := range []struct{ key, name string }{{AppMail, "mail"}, {AppForgejo, "Forgejo"}, {AppFiles, "the file app"},
		{AppVault, "the password manager"}, {AppNews, "the newsletter app"}} {
		if !t.has(a.key) {
			out = append(out, a.name)
		}
	}
	return out
}

// joinAnd: "a", "a and b", "a, b and c".
func joinAnd(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// tokenApps: the apps whose own credentials outlive a login-server
// logout or disable (and that admin_suspend stops), present ones only.
func (t *Tools) tokenApps() []string {
	var out []string
	if t.has(AppMail) {
		out = append(out, "mail")
	}
	if t.has(AppForgejo) {
		out = append(out, "Forgejo")
	}
	if t.has(AppFiles) {
		out = append(out, "the file app")
	}
	return out
}

var numWord = []string{"zero", "one", "two", "three", "four"}
