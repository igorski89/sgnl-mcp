# sgnl-mcp

The MCP gateway of an [SGNL](https://github.com/igorski89/sgnl) instance: one
[Model Context Protocol](https://modelcontextprotocol.io) endpoint over the
instance's apps, so a person can work with their mail, calendar and files
from Claude, Codex or their own client, logged in with their SGNL account.

Status: proof of concept (M2+): reads, private and reversible writes, and
sending a draft after the person confirms it. Nothing is ever deleted, and
nothing is sent without that confirmation.

For people using it: [docs/user-guide.md](docs/user-guide.md) (what to ask, what
needs your click, staying safe). For the instance's admins:
[docs/admin-guide.md](docs/admin-guide.md) (the admin connection: people,
groups, the server's health).

## Tools

| tool | app | does |
|---|---|---|
| `my_sessions` | login server (admin API, own account only) | open session count and recent logins (when, IP) of the caller; `SGNL_MCP_SELF_ACCOUNT` |
| `logout_everywhere` | login server (admin API, own account only) | end every login-server session and token of the caller, **after they confirm** (mail app passwords, Forgejo and file-app tokens stay); the username is never an input; only with the admin write client |
| `whoami` | login server | username, name, email, groups |
| `day_overview` | all | today's events, unread mail, files changed today |
| `mail_search` | mail (JMAP) | messages by words / sender / date / folder / unread: id, folder, sender, subject, date, preview |
| `mail_read` | mail (JMAP) | one message as plain text (hidden text removed), attachments listed |
| `mail_thread_read` | mail (JMAP) | a whole conversation |
| `mail_attachment_read` | mail (JMAP) | an attachment as text |
| `mail_attachment_save` | mail → files | an attachment as a new file in the drive (personal space by default; shared space: confirmation) |
| `mailbox_list` | mail (JMAP) | folders with unread counts; also the shared mailboxes the person is a member of |
| `mail_draft_create` | mail (JMAP) | new mail, reply, reply-all or forward, saved in Drafts; optionally from one of the person's other addresses (`from`) |
| `identity_list` | mail (JMAP) | the addresses the person (or a shared mailbox) can send from: own address and aliases |
| `mailbox_size` | mail (JMAP) | mail space used, the limit and percent, the largest folders by count |
| `mail_draft_update` | mail (JMAP) | change a draft (replaced by a new draft) |
| `mail_flag` | mail (JMAP) | read / unread, flagged, labels (keywords; never system ones); `mail_search` filters by label |
| `mail_move` | mail (JMAP) | move between folders; never to Trash, Junk, Sent or Drafts |
| `mail_folder_create`, `mail_folder_rename` | mail (JMAP) | create a folder, rename one of the person's own (never a standard one); never delete. In a shared mailbox **only after the person confirms** |
| `mail_trash` | mail (JMAP) | move mail to Trash (at most 25), **only after the person confirms**; restorable |
| `out_of_office_get` | mail (JMAP) | the automatic reply: on/off, dates, text |
| `out_of_office_set` | mail (JMAP) | switch it on (**only after the person confirms** dates and whole text; plain text) or off |
| `mail_send` | mail (JMAP) | send a draft, **only after the person confirms**; the question names a sender other than the main address |
| `calendar_list` | calendar (JMAP) | the person's calendars and those shared with them, with whether they may add events |
| `event_list` | calendar (JMAP) | events in a date range (own, or with `account` a shared calendar); each meeting of a repeating series on its own day (the gateway expands series itself: the mail server's query finds a series only by its first day) |
| `event_read` | calendar (JMAP) | one event in full: organizer, attendees and their answers |
| `event_create` | calendar (JMAP) | a private event, no participants; into a calendar shared with the person (if they may add) **only after the person confirms** |
| `event_update` / `event_cancel` with `account` | calendar (JMAP) | in a calendar shared with the person that lets them change any event (mayWriteAll), **always asked**: private entries (no one mailed) or meetings its owner organizes (updates in the owner's name) |
| `event_invite` | calendar (JMAP) | a meeting with attendees, who get invitations, **only after the person confirms** |
| `event_import` | mail → calendar | add an invitation received by mail (e.g. from outside) to the calendar, **only after the person confirms**; mails no one |
| `event_respond` | calendar (JMAP) | answer an invitation (accept/decline/maybe); the organizer is mailed, **only after the person confirms** |
| `event_update` | calendar (JMAP) | change time, title, place or text of the person's own event; for a meeting **only after the person confirms**, attendees get the update |
| `event_cancel` | calendar (JMAP) | cancel a meeting the person organizes (attendees get a cancellation) or delete a private event, **only after the person confirms** |
| `availability_get` | calendar (JMAP) | colleagues' free/busy |
| `contact_search` | contacts (JMAP) | address book and company directory |
| `contact_create`, `contact_update` | contacts (JMAP) | add or change a card in the person's address book (name, emails, phones, company, title, note) |
| `contact_delete` | contacts (JMAP) | delete one card, **only after the person confirms**, seeing it |
| `contact_groups`, `contact_group_create`, `contact_group_update` | contacts (JMAP) | the person's contact groups with members; create one; rename, add or remove members (members are cards of the address book) |
| `file_search` | files (OpenCloud) | files and folders by name and/or by words inside them (the file app's content index), across all spaces the person can see; never match excerpts (the index holds hidden text too) |
| `file_read` | files (OpenCloud) | a file as text (text, Markdown, CSV, HTML, PDF, .docx/.odt, spreadsheets .xlsx/.ods, presentations .pptx/.odp; hidden sheets, rows, slides and text left out) |
| `folder_list` | files (OpenCloud) | spaces, or a folder's contents |
| `file_share` | files (OpenCloud) | share a file or folder in the personal space with one colleague (view/edit), **only after the person confirms**; no links |
| `file_save` | files (OpenCloud) | a new file, never overwriting: text, a Word `.docx` from Markdown or an Excel `.xlsx` from typed sheets (generated with the standard library: no macros, no formulas, nothing fetched); **a project space or shared folder needs a confirmation** |
| `file_office_edit` | files (OpenCloud) | change an existing `.xlsx` (append rows, set cells, add a sheet; never a formula, formula cells never overwritten, merged cells only at their top-left) or `.docx` (append at the end; replace an exact text that occurs once within one run), **only after the person confirms every change**, bound to the version shown (If-Match); only the parts that must change are rewritten, the rest is copied byte for byte; macro, encrypted, strict-OOXML and old binary files refused |
| `file_copy` | files (OpenCloud) | copy a file or folder, also into another space, never over a name; **asks where others see the copy** |
| `folder_create` | files (OpenCloud) | a new folder (same rule) |
| `file_move` | files (OpenCloud) | rename/move within a space, never over a name; **asks where others see it** |
| `file_trash` / `file_trash_list` / `file_restore` | files (OpenCloud) | to the trash bin (**always asks**), list it, restore to the old place |
| `file_versions` / `file_version_restore` | files (OpenCloud) | a file's versions; restore one (**asks**; the current content becomes a version) |
| `file_shares` / `file_unshare` | files (OpenCloud) | what's shared with/by the person; stop one share (**asks**) |
| `file_edit` | files (OpenCloud) | change a text file in the personal space (exact replacements or an append), **only after the person confirms**, and only if the file is still the version shown |

Newsletter tools (listmonk, when `SGNL_MCP_NEWSLETTER_URL` is set; the person acts as their own listmonk user, matched by email, with that user's role):

| Tool | What |
|---|---|
| `newsletter_lists` / `newsletter_subscribers` / `newsletter_subscriber_read` | lists with counts and recipients; subscribers by words, list, status (at most 50 a page); one subscriber with shortened attributes |
| `newsletter_campaigns` / `newsletter_campaign_read` / `newsletter_stats` | campaigns (no bodies); one with its text and up to how many it reaches; totals, views, clicks, bounces, links, subscriptions (counts only) |
| `newsletter_templates` / `newsletter_template_read` / `newsletter_bounces` | templates and their source; bounced mail |
| `newsletter_campaign_draft_create` / `_draft_update` | campaign drafts: nothing goes out, no question |
| `newsletter_campaign_send` | send now, schedule, or resume (**asks**, with lists, up to how many people, subject, when) |
| `newsletter_test_send` / `newsletter_tx_send` | a test to a few existing subscribers (default: the person); a transactional mail to up to 10 (**asks**, recipients shown) |
| `newsletter_campaign_stop` / `newsletter_campaign_delete` | pause, cancel, unschedule; delete (**asks**) |
| `newsletter_list_create` / `_update` / `_delete` | lists (**asks**) |
| `newsletter_subscriber_add` / `_update` / `newsletter_subscription_change` / `newsletter_subscriber_blocklist` / `_delete` | subscribers and their subscriptions (**always asks**, saying when listmonk mails an opt-in request and when consent is recorded) |
| `newsletter_template_create` / `_update` / `newsletter_bounce_delete` | (**asks**) |

Not offered: listmonk's settings, users, roles, imports, raw SQL queries and bulk changes.

## Admin endpoint

With `SGNL_MCP_ADMIN_CLIENT_ID` / `SGNL_MCP_ADMIN_CLIENT_SECRET` set, the
gateway also serves `<public host>/admin/mcp`, a separate MCP connection with
read-only admin tools (`admin_users`, `admin_user`, `admin_groups`,
`admin_events`, `admin_audit`, and `admin_offboarding`, a found / nothing /
NOT CHECKED checklist of what a person still has across the systems the
gateway can see; its hints name the operator's instance from
`SGNL_MCP_INSTANCE`) over the login server's admin API. It takes
only tokens issued for it (its URL in `aud`), and only members of
`SGNL_MCP_ADMIN_GROUPS` (default `admins`) by the login server's current
groups. The admin client is read scope only; every call is logged with the
acting person.

Changes to people and groups need a second, separate client,
`SGNL_MCP_ADMIN_WRITE_CLIENT_ID` / `_SECRET` (scopes `authelia.admin.read` and
`authelia.admin.write`); without it there are no write tools, so writing can be
switched off on its own. The write tools make only the changes
`bin/sgnl-id` makes, with the same outcome, and **each one only after the
admin confirms** in their app (the same rule as the person's own confirmed
actions: any app that can show the question):

| Tool | Does | Refused |
|---|---|---|
| `admin_invite` | new login in `sgnl_invited` only (no app yet) and a set-up link (password + passkey, 72 h) to an address they can read now; the question marks it "(outside)" or "(a COMPANY mailbox)" | the account's own future address `<user>@<company domain>`; an existing username |
| `admin_finish_invite` | sets `<user>@SGNL_MCP_ADMIN_USER_DOMAIN`, swaps `sgnl_invited` for `sgnl_users` plus the groups named | until they have a password and a passkey |
| `admin_group_add` / `admin_group_remove` | memberships; the question lists what each group opens or closes (`SGNL_MCP_ADMIN_GROUP_APPS` for the instance's own groups); adding to an admin group says ADMIN RIGHTS first | removing yourself from an admin group or `sgnl_users` |
| `admin_group_create` | a new, empty group | an existing name |
| `admin_setup_email` | a set-up link to the address on file (24 h) | disabled accounts |
| `admin_logout` | ends all their sessions and tokens | yourself |
| `admin_disable` / `admin_enable` | disable ends every session and token; **the admin types the username** to confirm | disabling yourself |
| `admin_suspend` / `admin_resume` | a person's access in four places, reversibly: login server (disabled), mail logins incl. app passwords (`permissions` between Inherit and authenticate off, only on plain user accounts; needs the mail server fork's exemption and the write key), Forgejo `prohibit_login` (`SGNL_MCP_FORGEJO_URL` / `_TOKEN`: a dedicated site admin's token, scope write:admin), file-app `accountEnabled` (`SGNL_MCP_OPENCLOUD_URL`, as the admin). Each system is read first and only changed if needed; the result lists each ✓/✗. **Suspend: the admin types the username** | yourself; `SGNL_MCP_FIRST_ADMIN`; administrator mail accounts (reported, the rest done) |
| `admin_sync` | the newsletter app's (listmonk) accounts follow the login server: everyone in `sgnl_users` (`SGNL_MCP_SYNC_GROUP`) with an email gets one (matched by email, role `SGNL_MCP_NEWSLETTER_ROLE`, default Super Admin, password login off), its status follows their login, accounts of people no longer in the group are disabled. Dry run by default; `apply` asks with the whole list | a login-server answer with more than 25% fewer people than the app has enabled |

`admin_invite` and `admin_finish_invite` exist only with
`SGNL_MCP_ADMIN_USER_DOMAIN`. `admin_sync` exists with the newsletter app
(`SGNL_MCP_NEWSLETTER_URL`) and acts as the calling admin (their own
exchanged token, so listmonk shows who; no stored key; users and roles
only, never deleted). After finish-invite, group, disable and enable
changes the sync runs by itself, but only adds and follows the login's
status; disabling people who left the group is left to `admin_sync`. A
failed sync is reported in the result and never undoes the change.

The password manager (Vaultwarden) follows the same way with its
organisation API key (`SGNL_MCP_VAULT_URL`, `SGNL_MCP_VAULT_ORG_CLIENT_ID`
/ `_SECRET`; `SGNL_MCP_VAULT_GROUPS` as `vault-group=login-group,…`,
`SGNL_MCP_VAULT_EXCLUDE` usernames never made members). That key can only
import, so the gateway can't read the vault: it sends the members (new
people invited by email, disabled logins revoked) and the managed groups
(externalId `keycloak:<login group>`, kept from the first sync), set
exactly. After a change it sends that without `overwriteExisting`, so
nobody is removed. `admin_sync` sends it with `overwriteExisting`, which
removes members from earlier syncs (those with an externalId) who are in
none of the groups; people invited by hand and owners stay; the admin then
types the group name to confirm. An owner still confirms new members and
sets collections and their access in the vault: the key can't, and the
results say so. The mailbox itself isn't touched. The password
manager follows with `SGNL_MCP_VAULT_URL` (see below); without it, group
results say to run `bin/sgnl-vault-sync`. Never:
deleting people, passwords or passkeys, lockouts.

Operations, read-only, also on the admin endpoint:

| Tool | Reads |
|---|---|
| `ops_alerts` | alerts firing now (most severe first), silenced ones after |
| `ops_host` | disk, memory, CPU now and their worst in 24 h, 24 h disk forecast, load, OOM kills, up since |
| `ops_apps` | per running container: deploy version (from its name), started at, restarts in 24 h, memory against its limit |
| `ops_backups` | per backup job the last success and its age, whether the last run failed; the last restore drill |
| `ops_certs` | certificate expiry of `SGNL_MCP_CERT_HOSTS` (a TLS handshake, as any visitor) |

The first four go through Grafana (`SGNL_MCP_GRAFANA_URL`) **with the admin's
own token**, exchanged for `SGNL_MCP_GRAFANA_AUDIENCE` and sent as
`X-JWT-Assertion` (Grafana's JWT auth, its `aud` pinned to that audience).
The gateway holds no monitoring credential, runs only fixed queries (two
Grafana paths, GET only) and reads no logs. Backups come from the backup
job's own metrics (`sgnl_backup_last_success_timestamp_seconds{job}`,
`sgnl_backup_last_run_timestamp_seconds{job}`,
`sgnl_restore_drill_last_success_timestamp_seconds`).

Mail admin, read-only, with `SGNL_MCP_STALWART_API_KEY` (an API key of a
dedicated machine account on the mail server whose permissions are only
`authenticate`, `sysAccountGet/Query`, `sysDomainGet/Query`,
`sysQueuedMessageGet/Query`): `mail_mailboxes` (shared mailboxes with
their members, people with addresses, aliases, quota used), `mail_mailbox`,
`mail_queue` (outbound mail still queued: recipients, status, the
receiving server's reply, retries) and `mail_delivery` ("was it
delivered?"). The gateway asks only for listed properties, never a queued
message's `blobId` (with which its content could be downloaded) or
credentials, strips `blobId` from any answer, and has no download code.

Mail admin changes (needs a patched mail server: see below), with a
second key `SGNL_MCP_STALWART_WRITE_API_KEY` (the same account's
permissions plus `sysAccountUpdate`; leave it unset to switch changes off
alone): `mail_group_member_add` / `_remove` (a person in or out of a shared
mailbox) and `mail_quota_set` (a size or "no limit", never below what is
used). Each is confirmed by the admin, bound to what they were shown. The
live mail server is the record for members (keep them out of the
instance's mail plan). Each change is one `x:Account/set` with exactly one
update of `memberGroupIds` or `quotas`, as a whole object: the server's
current value with the one change, so other quota keys survive. Never:
creating or deleting accounts, groups or mail; the last member of a shared
mailbox; machine accounts (`SGNL_MCP_MAIL_PROTECTED`, default
`mcp-gateway,ses-relay`, and any account without a login of the same name);
**aliases**. With a login directory (OIDC), an alias decides whose account
a login lands in: an alias like newhire@ on an admin's account would put
the new hire into it. Aliases are changed only by the operator, on the
server, and the guard refuses any update carrying them.

Inbound mail waiting after a mail server outage, where inbound mail comes
through AWS SES (stored in S3, relayed by a forwarder, parked in a queue
after failed tries): with `SGNL_MCP_MAIL_REPLAY_FUNCTION` (the operator's
replay function in AWS Lambda, a bare name), `SGNL_MCP_MAIL_REPLAY_REGION`
and an AWS key `SGNL_MCP_MAIL_REPLAY_AWS_ACCESS_KEY_ID` /
`_SECRET_ACCESS_KEY` that may only invoke that one function
(`lambda:InvokeFunction`), `mail_inbound_waiting` (how many, read-only) and
`mail_inbound_replay` (confirmed by the admin) appear; with none of the four
set they don't, and some without the others stops the gateway at start.
The gateway sends only `{"action":"status"}` or `{"action":"replay"}`,
signed with SigV4 (no AWS SDK), and gets counts back: never addresses,
subjects or content, and the function's error text isn't passed on. One
replay run lasts up to about a minute (the call's limit is 90 s); when more
are waiting the answer says to run it again, each run confirmed.

Project spaces (file app), with `SGNL_MCP_ADMIN_SPACES=1` and
`SGNL_MCP_OPENCLOUD_URL`: `files_spaces` (project spaces with members,
roles, quota and use), and, each confirmed: `files_space_create` (the admin
stays co-manager), `files_space_member_add` / `_remove` / `_role` (viewer,
editor, manager; only in spaces the admin manages; never the last manager
or themselves), `files_space_quota` (never below use). They call
OpenCloud's Graph API with the admin's own exchanged token (OpenCloud gives
admins its Admin role from the login groups), so no extra credential. Only
`/graph/v1.0/drives` (list, create a project space, PATCH of the quota
only), `/graph/v1beta1/drives/{id}/root/{invite,permissions}` (one
recipient and one space role per call) and user/group lookup: never a
DELETE of a drive (disable/purge), never other drive properties.

`mail_group_create` (with `SGNL_MCP_MAIL_GROUP_CREATE=1`): a new shared
mailbox (a Stalwart Group: name, domain, sender name only; no aliases,
roles or quotas) and its first members, confirmed. Refused: addresses in
use (including disabled aliases), reserved names, any login username (an
OIDC login for a group's address is refused, so it would block that
person's mail). Needs `sysAccountCreate` on the write key and the mail
server's exemption of exactly such group creates from its grant check. Not
offered: delete (it deletes the mail) and rename.

**Stalwart 1.1.1 refuses these changes as shipped:** before any account
update it requires the caller to hold every permission of the target
account (`validate_account_access`), i.e. the user role's mail
permissions. Giving the gateway's account those would let a leaked write
key add itself to shared mailboxes and read them, so don't. The changes
need a server patch that skips that check only when an update touches
nothing but `memberGroupIds` or `quotas` (credentials, roles, permissions
and aliases keep the full check). SGNL runs a Stalwart build with exactly that patch; on stock Stalwart,
leave the write key unset.

## Audit trail

With `SGNL_MCP_AUDIT_DB` (e.g. `/data/audit.db`, a volume writable by the
container's user) the gateway keeps a durable record of every tool call on
both connectors in a separate SQLite file (`modernc.org/sqlite`, pure Go;
WAL, busy timeout, `synchronous=FULL`). Rows are only inserted, and deleted
when older than the retention (`SGNL_MCP_AUDIT_RETAIN_ADMIN`, default
`365d`; `SGNL_MCP_AUDIT_RETAIN_USER`, default `90d`; purged at start and
daily). Per call: `called` (who: username, sub, AI app client, session,
source IP as the proxy saw it; the arguments) → `asked` (the question) →
`answered` (accept, decline, expired, mismatch, typed mismatch, no
elicitation…, with the time to answer) → `backend` (each request made: method,
host, path without query, status; JMAP method names) → `done` (outcome,
error, a summary of the result). Refused callers get rows too (at most 20
per person per hour). Never tokens, headers or keys.

- **Levels** per connector, `SGNL_MCP_AUDIT_ADMIN` / `SGNL_MCP_AUDIT_USER`:
  `off`, `meta` (who, targets, sizes; every other argument as SHA-256 and
  length; the question as a hash for people's own calls), `full` (also the
  arguments as JSON, each field capped at 64 KB, and the question's text).
  Defaults: admin `full`, user `meta`. Meta is default-deny: the fields
  stored in clear are listed in `internal/tools/audit_fields.go` and a test
  fails when a tool has a field in neither list.
- **Failure:** an admin change whose `called` row, or whose accepting
  `answered` row, can't be written doesn't happen (fail closed); admin reads
  and people's calls go on (fail open), unless `SGNL_MCP_AUDIT_USER_STRICT`
  closes people's changes too. Every failure logs `audit write failed`
  (alert on it); `SGNL_MCP_METRICS_ADDR` optionally serves Prometheus
  metrics on an internal address.
- **Reading:** `mcp_audit_search` on the admin connector (by person, tool,
  time, call, target), itself audited. People's own calls show only the
  meta record; the target filter never searches their full arguments.
- Calls rejected by the MCP SDK before reaching a tool (arguments that
  don't match the tool's schema) aren't recorded.

## How it works

- **Login:** the gateway is an OAuth 2.1 resource server. It publishes
  Protected Resource Metadata (RFC 9728) naming the instance's login server;
  MCP clients log the person in there. It accepts only tokens from that
  issuer whose audience names the gateway (`SGNL_MCP_CLIENT_ID`, or its
  public URL as an RFC 8707 resource indicator), with at least 10 s left.
- **No token passthrough:** the gateway trades the person's token for a
  short-lived one of its own (RFC 8693 token exchange) and calls the app with
  that. The apps see the person, with their own permissions; the gateway
  holds no master credentials. The exchange happens when a request arrives:
  if the login server refuses the login (revoked, rotated out, logged out),
  the client gets 401 `invalid_token` and refreshes. The app token is kept in
  memory for that one login token (never another of the same person) and
  app until 30 s before either expires; concurrent calls share one exchange.
  With `SGNL_MCP_MAIL_AUDIENCE` / `SGNL_MCP_FILES_AUDIENCE` set, each app
  gets a token for its own audience, so an app that checks `aud` refuses a
  token meant for the other (the `aud_check` experiment shows it).
- **Key set:** the issuer's signing keys are fetched at most once a minute,
  so junk tokens can't make the gateway hammer the login server; only
  public-key algorithms are accepted.
- **Narrow writes:** the JMAP client allows only the methods the tools need
  (no destroy except replacing a verified draft; mail submission only from
  `mail_send`); the OpenCloud client only reads and creates new files.
- **Identity check:** apps that update the account (and its role) from the
  token they get (OpenCloud) are only called when the gateway's token
  carries exactly the person's username, name, email and groups.
- **Untrusted content:** mail and file content is written by others. The
  tools and server instructions say so, hidden text is removed, and anything
  that leaves the person's own space (sending, saving to a shared space) needs
  their confirmation in the client.
- **Naming:** each instance is shown as `SGNL - <instance>`
  (`SGNL_MCP_LABEL`), so people with several SGNL connections don't mix
  them up.
- **Logs:** one line per tool call (who, which tool, outcome), never content.

## Run

```
go run ./cmd/sgnl-mcp
```

with `SGNL_MCP_LABEL`, `SGNL_MCP_ISSUER` and `SGNL_MCP_CLIENT_SECRET` set,
plus the URL of each app the instance runs (`SGNL_MCP_JMAP_URL` for the mail
server, `SGNL_MCP_OPENCLOUD_URL`, …) and optionally `SGNL_MCP_PUBLIC_URL`,
`SGNL_MCP_ADDR` and `SGNL_MCP_CLIENT_ID`; see `cmd/sgnl-mcp/main.go`.

Every app is optional, the mail server too. An instance that keeps its
company mail elsewhere (Google, Microsoft, …) leaves out
`SGNL_MCP_JMAP_URL`. People then get no mail, calendar, contacts,
out-of-office, availability or day-overview tools, and admins get no mail
tools. Leave out every variable of an app the instance doesn't run.
`admin_suspend`, `admin_resume` and `admin_offboarding` then skip that app
and say so ("no mail server on this instance"). A skip isn't a failure.
One exception: with a mail server but no Stalwart write key, mail stays ✗
as before. Without a mail server, `admin_invite` accepts the person's
company address for the set-up link, since that mailbox already exists
elsewhere. `SGNL_MCP_VAULT_URL` without the organisation's API key starts
anyway, with a warning, and the vault counts as not set up yet until an
owner has created the organisation and its key is stored. The login server
needs a confidential client for the gateway with token exchange
(impersonation) allowed, and a client for each MCP client (e.g. Claude Code:
public, PKCE, its access tokens' audience including the gateway's client id).
Both get the scopes `openid profile email groups`, and the identity claims
(`preferred_username`, `email`, `name`, `groups`) must be in the JWT access
tokens themselves. Keycloak and Authelia (with token exchange) both work.
Then, in Claude Code:

```
claude mcp add --transport http --client-id <client> --callback-port <port> sgnl-<instance> <public url>
```

## Smoke test

`cmd/sgnl-mcp-smoke` calls every user tool against the real apps through a
running gateway, as two dedicated test accounts, and prints a table of
tool, step, ok/failed/skipped and time. The exit code is 0 when every step
passes, 1 when one fails, 2 when the run can't start, and 3 when a new login
is needed.

- **What it does with confirmations:**
  - Private changes, and changes between the two accounts, are accepted
    after 2 s. That includes mail, invitations, sharing, and sending as a
    shared mailbox both accounts are in.
  - Anything to an outside address is checked (OUTSIDE, the recipients,
    From) and then declined. So is `logout_everywhere`.
  - A question is accepted only if it names a `[smoke]` item or the run's
    id, says nothing goes OUTSIDE, and names no address other than the test
    accounts'. The one exception is switching on an automatic reply, which
    always mentions OUTSIDE: it is set for a window a month ahead and
    switched off again within the run.
- **Before anything changes**, `whoami` must match the expected usernames,
  the two accounts must differ, and neither may be an admin.
- **Clean-up:** everything it creates is named `[smoke] …`. A sweep removes
  any run's leftovers at the start and this run's items at the end. One
  `[smoke] folder` per mailbox stays, because no tool deletes mail folders.
- **Coverage:** `internal/smoke/matrix.go` says how each tool is covered. A
  test fails when a registered tool is missing from it or has no step.
- **Settings:** the environment is documented at the top of
  `cmd/sgnl-mcp-smoke/main.go`. Tokens come from two files (JSON with a
  refresh token, mode 600), which are rewritten when the token is refreshed.
  `-read-only` makes no changes; `-only tool,…` limits the run.
  The newsletter steps run only with `-newsletter`: they create and delete
  `[smoke]` items in listmonk and send a test and a transactional mail to
  the second account, so they're meant for a test instance (mail caught).
  `-protocol 2025-11-25` connects as an older client that only knows
  elicitation. Confirmations then come as a separate question during the
  call, not as an input request in the result. The run fails if the
  gateway agrees on another version.
- **Timing:** each run uses most of a person's burst of outward actions
  (sending, inviting, sharing). Leave about 20 minutes between full runs;
  otherwise steps show as `rate-limited` rather than failing silently.
- **End check:** a final "nothing left" step fails if any `[smoke]` item
  remains.

## Container

`ghcr.io/igorski89/sgnl-mcp:<version>` (published for `v*` tags; see
`Dockerfile`) listens on `0.0.0.0:8765`, logs JSON lines and serves
`/health`. Off loopback it refuses to start unless it is told who may use
it: `SGNL_MCP_ALLOW_USERS` (usernames or emails) and/or
`SGNL_MCP_ALLOW_GROUPS`, or `SGNL_MCP_ALLOW_ALL=1`. `SGNL_MCP_DEBUG` works
only on loopback.

## Guard rails

- Newsletter: every tool is a read, a campaign draft or asks the person
  first (a test checks every registered newsletter tool), so an app
  that can't ask gets reads and drafts only. Sends, deletes and consent
  changes (recording that someone agreed, opt-in mail) say so in the
  question. Only drafts are changed without a question: a scheduled or
  paused campaign was approved as it is. Test and transactional mail go
  only to existing, not blocklisted subscribers, checked before anything
  is sent. Names, attributes and campaign text are marked as written by
  others, stripped of invisible characters and shortened; pages hold at
  most 50. The client can call only an allow-list of routes: no raw SQL,
  bulk or "all" forms, settings, users, roles or imports.

- Mail: the gateway writes drafts; `mail_send` sends a draft only after
  the person says yes in their app, shown every recipient (Bcc included)
  and what is special about them (outside the company, never written to
  before), plus a warning when outside mail was read shortly before.
  Sender and Reply-To must be the person's own; at most 50 recipients;
  drafts stay in Drafts; nothing is deleted except a draft being replaced.
  `mail_trash` moves mail to Trash (restorable) after the person confirms
  the listed mails; nothing is ever destroyed.
  Shared mailboxes: every mail tool takes an optional `account`, one
  the mail server lists for the person (it enforces who may do what);
  sending from one needs a sending address the server gives the person
  there, and the confirmation asks "Send this email AS <address>?".
  The out-of-office reply (it answers every sender) is switched on only
  after the person confirms the dates and the whole text; plain text only,
  through its own path in the JMAP client. Forwarding and filters stay
  impossible.
- Calendar: events with attendees (which send invitations) only through
  `event_invite`, after the person confirms; the mail server makes the
  person the organizer, the gateway can't set organizer or reply address.
  Answers (`event_respond`: only the person's own participation status),
  changes to their own meetings (`event_update`: time, title, place, text,
  never who is invited) and cancellations (`event_cancel`: one event) each
  have their own narrow path in the JMAP client and need the person's yes;
  nothing is mailed about an event that is over. Repeating series: an
  attendee answers the whole series (the mail server refuses answers to
  single meetings); the organizer changes or cancels one meeting
  (`occurrence`, sent as the whole `recurrenceOverrides` object, existing
  overrides kept) or the title, place and text of all; the rule itself and
  the attendees are never changed. Invitations from outside aren't added by the mail
  server itself; `event_import` adds one from the received mail after the
  person confirms (organizer shown, OUTSIDE marked), only if they are an
  attendee, without alerts or links, and without mailing anyone.
- Files: `file_save` only makes new files; saving into a shared space
  needs the person's confirmation. `file_edit` changes a text file in the
  personal space after the person confirms the changes shown; the gateway
  applies exact replacements to the whole file as it is on the server
  (larger than 2 MB is refused, never cut), and writes only if the file is
  still the version shown: checked just before, and sent as If-Match
  (`Overwrite` is the client's only way to replace a file). Sharing: one colleague at a time, from the personal space,
  view or edit, after the person confirms; the client's only POST is that
  invite (no public links); `file_unshare` removes one grant (its own
  DELETE path) after the person confirms. Moves, the trash bin
  (`file_trash` always asks; DELETE never reaches a trash bin), restore
  and version restore each have their own client path; anything written
  where others see it (project space, or a folder the person shares) asks
  first.
- Confirmations are asked of the person through MCP elicitation and bound
  to the exact request; the model only sees the outcome. Clients without
  elicitation can't do confirmed actions. Any app that can show the
  question may ask. There is no list of trusted apps and no minimum
  answer time: an app could fake either, so the gateway doesn't try.
- Mail and file text reaches the model as a person would see it: hidden
  HTML text and invisible characters are dropped.
- Per person: rate limits per kind of call (read, write, outward); a
  change the person confirms costs two, both paid when the question is
  asked, so their yes is never refused for the budget (answers are only
  capped against replays). Every call is logged with its outcome, never
  content.

## License

MIT. The container image also carries the license texts of Go and of every library compiled into the
binary (all MIT, BSD or Apache-2.0) in `/licenses`; the image build gathers them and fails when one is missing.
