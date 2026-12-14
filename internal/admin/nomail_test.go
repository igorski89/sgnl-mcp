package admin

import (
	"context"
	"strings"
	"testing"
)

// noApps: an instance with only the login server (no mail server, file
// app, Forgejo, password manager or newsletter app).
func noApps() map[string]string {
	return map[string]string{AppMail: NoApp(AppMail), AppFiles: NoApp(AppFiles), AppForgejo: NoApp(AppForgejo),
		AppVault: NoApp(AppVault), AppNews: NoApp(AppNews)}
}

// Without the other apps, suspend changes the login server and skips the
// rest, saying so; a skip isn't a failure. Resume the same.
func TestSuspendWithoutOtherApps(t *testing.T) {
	fl, read, write := newFake(t)
	at := writeTools(read, write)
	at.Absent = noApps()
	cs, asked := wsession(t, at, typed("hugo"))
	txt, isErr := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if isErr || !fl.users["hugo"].Disabled {
		t.Fatal(txt)
	}
	q := (*asked)[0].Message
	for _, want := range []string{"Login server: enabled → disabled",
		"Mail: skipped, no mail server on this instance: block their mailbox where the company's mail is hosted",
		"Forgejo: skipped, no Forgejo on this instance", "Files: skipped, no file app on this instance",
		"Nothing is deleted: groups stay. admin_resume"} {
		if !strings.Contains(q, want) {
			t.Errorf("question lacks %q: %s", want, q)
		}
	}
	for _, want := range []string{`"done":"suspended"`, `"failed":0`, "– Mail: skipped: no mail server on this instance", "– Forgejo: skipped", "– Files: skipped"} {
		if !strings.Contains(txt, want) {
			t.Errorf("result lacks %q: %s", want, txt)
		}
	}
	if strings.Contains(txt, "Mail apps connected") || strings.Contains(txt, "Password manager") {
		t.Errorf("speaks of absent apps: %s", txt)
	}
	// Again: nothing to change, nothing failed.
	if txt, _ := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"}); !strings.Contains(txt, `"done":"nothing to change"`) || !strings.Contains(txt, `"failed":0`) {
		t.Errorf("again: %s", txt)
	}
	cs2, asked2 := wsession(t, at, yes)
	txt, isErr = call(t, cs2, "admin_resume", map[string]any{"username": "hugo"})
	if isErr || fl.users["hugo"].Disabled || !strings.Contains(txt, `"failed":0`) {
		t.Fatal(txt)
	}
	if q := (*asked2)[0].Message; !strings.Contains(q, "unblock it there") || strings.Contains(q, "git tokens") || strings.Contains(q, "mail app passwords") {
		t.Errorf("resume question: %s", q)
	}
}

// With a mail server but no key that may change it, mail stays a failure
// (it's there and wasn't blocked), as before.
func TestSuspendMailWithoutKeyStillFails(t *testing.T) {
	_, read, write := newFake(t)
	at := writeTools(read, write)
	at.Absent = map[string]string{AppForgejo: NoApp(AppForgejo), AppFiles: NoApp(AppFiles)}
	cs, _ := wsession(t, at, typed("hugo"))
	txt, _ := call(t, cs, "admin_suspend", map[string]any{"username": "hugo"})
	if !strings.Contains(txt, `"failed":1`) || !strings.Contains(txt, "✗ Mail: not changed: the gateway has no mail key") {
		t.Errorf("%s", txt)
	}
}

// Offboarding lists absent apps as such: not NOT CHECKED, not "nothing".
func TestOffboardingWithoutOtherApps(t *testing.T) {
	at, _ := offTools(t)
	at.Mail, at.Files = nil, nil
	at.Absent = noApps()
	out, txt := offboard(t, at, "hugo")
	for _, sec := range []string{"Mail", "Files", "Forgejo", "Vaultwarden", "listmonk"} {
		if c := section(t, out, sec); c.State != stSkip || !strings.Contains(c.Line, "not on this instance") {
			t.Errorf("%s: %+v", sec, c)
		}
	}
	if c := section(t, out, "Mail"); !strings.Contains(c.Line, "where the company's mail is hosted") {
		t.Errorf("mail: %s", c.Line)
	}
	if strings.Contains(txt, "Mail: mailbox") || strings.Contains(txt, "Files: account") {
		t.Errorf("per-app sections of absent apps: %s", txt)
	}
	if out.NotChecked != 0 || !strings.Contains(out.Summary, "5 section(s) skipped: not on this instance") {
		t.Errorf("%d not checked: %s", out.NotChecked, out.Summary)
	}
}

// A vault that isn't set up yet is skipped with what to do.
func TestVaultNotSetUp(t *testing.T) {
	_, read, write := newFake(t)
	at := writeTools(read, write)
	at.Absent = map[string]string{AppVault: VaultNotSetUp}
	if n := at.vaultNote(); !strings.HasPrefix(n, "The password manager isn't set up yet: an owner creates the organisation") {
		t.Errorf("note: %s", n)
	}
	at.Absent[AppVault] = NoApp(AppVault)
	if n := at.vaultNote(); n != "" {
		t.Errorf("no vault: %q", n)
	}
}

// Without a mail server here the company address is elsewhere and fine
// for the set-up link; with one it's refused (it can't be read yet).
func TestInviteCompanyAddressWithoutMailServer(t *testing.T) {
	_, read, write := newFake(t)
	at := writeTools(read, write)
	cs, _ := wsession(t, at, yes)
	args := map[string]any{"username": "zoe", "name": "Zoe", "email": "zoe@co.example"}
	if txt, isErr := call(t, cs, "admin_invite", args); !isErr || !strings.Contains(txt, "own future address") {
		t.Errorf("with mail: %s", txt)
	}
	at.Absent = map[string]string{AppMail: NoApp(AppMail)}
	cs, _ = wsession(t, at, yes)
	txt, isErr := call(t, cs, "admin_invite", args)
	if isErr || !strings.Contains(txt, "is where the company's mail is hosted") {
		t.Errorf("without mail: %s", txt)
	}
}

// Descriptions don't promise absent apps; with every app there they're
// as before (TestAdminToolsWithEverythingUnchanged).
func TestAdminDescriptionsWithoutOtherApps(t *testing.T) {
	at := allApps()
	at.Mail, at.MailWrite, at.Files, at.Drive, at.Forgejo, at.Vault = nil, nil, nil, nil, nil, nil
	at.Absent = map[string]string{AppMail: NoApp(AppMail), AppFiles: NoApp(AppFiles), AppForgejo: NoApp(AppForgejo), AppVault: VaultNotSetUp}
	got := string(toolsJSON(t, at))
	for _, bad := range []string{"mail logins", "Forgejo (web", "file app (apps", "Password manager: members", "mail_mailbox", "files_space",
		"removed from the vault", "app: newsletter or vault"} {
		if strings.Contains(got, bad) {
			t.Errorf("mentions %q", bad)
		}
	}
	for _, want := range []string{"the login server (account disabled, every session and token ends). Nothing is deleted.",
		"Not on this instance, so skipped: mail, Forgejo, the file app and the password manager.",
		"their access back in the same place (the login server)", "Newsletter (listmonk)",
		"types the group name when the login server lists far fewer people)."} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q", want)
		}
	}
	_ = context.Background
}

// finish_invite has no mail step: without a mail server it finishes as
// usual and says where the mailbox is; no free/busy sync reminder.
func TestFinishInviteWithoutMailServer(t *testing.T) {
	f, read, write := newFake(t)
	at := writeTools(read, write)
	at.FreeBusyShared = true
	at.Absent = map[string]string{AppMail: NoApp(AppMail)}
	cs, _ := wsession(t, at, yes)
	f.users["anna"].Credentials = []string{"password", "webauthn"}
	txt, isErr := call(t, cs, "admin_finish_invite", map[string]any{"username": "anna"})
	if isErr || !strings.Contains(txt, `"done":"set-up finished"`) || !strings.Contains(txt, "anna@co.example) is where the company's mail is hosted") ||
		strings.Contains(txt, "freebusy") {
		t.Fatalf("finish: %q", txt)
	}
	if d := string(toolsJSON(t, at)); !strings.Contains(d, "their company address is fine for the link") {
		t.Error("admin_invite's description doesn't say the company address is fine")
	}
}

func TestSuspendNoteCountsPlaces(t *testing.T) {
	at := &Tools{Absent: map[string]string{AppMail: NoApp(AppMail), AppFiles: NoApp(AppFiles)}}
	if n := at.suspendNote(); n != "Forgejo git tokens still work: for someone leaving, use admin_suspend (both places)." {
		t.Error(n)
	}
	if n := (&Tools{}).suspendNote(); n != "Mail app passwords, Forgejo git tokens and OpenCloud app tokens still work: for someone leaving, use admin_suspend (all four places)." {
		t.Error(n)
	}
}

// sgnl_users' built-in meaning names only the apps the instance runs; with
// all of them it reads as before.
func TestAllAppsMeaning(t *testing.T) {
	if got := allApps().apps(usersGroup); got != "sgnl_users: "+defaultApps[usersGroup] {
		t.Errorf("all apps: %s", got)
	}
	cases := []struct {
		absent map[string]string
		want   string
	}{
		{map[string]string{AppMail: NoApp(AppMail)}, "sgnl_users: ALL the company's apps (files, passwords, …)"},
		{map[string]string{AppMail: NoApp(AppMail), AppVault: VaultNotSetUp}, "sgnl_users: ALL the company's apps (files, passwords, …)"},
		{map[string]string{AppFiles: NoApp(AppFiles), AppVault: NoApp(AppVault)}, "sgnl_users: ALL the company's apps (mail, calendar, …)"},
	}
	for _, c := range cases {
		if got := (&Tools{Absent: c.absent}).apps(usersGroup); got != c.want {
			t.Errorf("%v: %s", c.absent, got)
		}
	}
	if got := (&Tools{Absent: map[string]string{AppMail: NoApp(AppMail)}, GroupApps: map[string]string{usersGroup: "ours"}}).apps(usersGroup); got != "sgnl_users: ours" {
		t.Errorf("the instance's own meaning wins: %s", got)
	}
}

// What a login-server logout leaves working: present apps only.
func TestStillWorking(t *testing.T) {
	if got := (&Self{}).StillWorking(false); got != "Mail app passwords, Forgejo git tokens and the file app's app tokens" {
		t.Errorf("all: %s", got)
	}
	if got := (&Self{Absent: map[string]string{AppMail: NoApp(AppMail)}}).StillWorking(true); got != "Forgejo git tokens and the file app's app tokens" {
		t.Errorf("no mail: %s", got)
	}
	if got := (&Self{Absent: AbsentFromEnv(func(string) string { return "" })}).StillWorking(false); got != "" {
		t.Errorf("none: %s", got)
	}
}
