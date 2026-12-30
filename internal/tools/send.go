package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/igorski89/sgnl-mcp/internal/auth"
	"github.com/igorski89/sgnl-mcp/internal/jmap"
	"github.com/igorski89/sgnl-mcp/internal/textx"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- mail_send: sends an existing draft, only after the person says yes
// in their app. The model can call the tool; it can't answer the question.

const maxRecipients = 50

// outsideWindow: how long after reading mail from outside a send gets the
// extra warning (that is when injected instructions would act).
const outsideWindow = 30 * time.Minute

// seen: when each person last had mail from outside the company read
// through the gateway (any session).
type seen struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (s *seen) mark(who string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]time.Time{}
	}
	s.m[who] = time.Now()
}

// readOutside: the warning fact if the person's assistant read mail from
// outside recently ("" if not).
func (t *Tools) readOutside(who string) string {
	if t.outside.recent(who) {
		return confirm.ReadOutside
	}
	return ""
}

func (s *seen) recent(who string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Since(s.m[who]) < outsideWindow
}

func domainOf(email string) string {
	_, d, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	return d
}

// internal: the address is in one of the company's domains (configured,
// or by default the person's own).
func (t *Tools) internal(ctx context.Context, email string) bool {
	d := domainOf(email)
	if d == "" {
		return false
	}
	if len(t.InternalDomains) > 0 {
		return slices.ContainsFunc(t.InternalDomains, func(x string) bool { return strings.EqualFold(x, d) })
	}
	me, _ := auth.Person(ctx)
	return d == domainOf(me.Email)
}

// sawMail: note mail from outside entering the conversation.
func (t *Tools) sawMail(ctx context.Context, from []address) {
	for _, a := range from {
		if !t.internal(ctx, a.Email) {
			me, _ := auth.Person(ctx)
			t.outside.mark(me.Username)
			return
		}
	}
}

// oneLine: a value someone else wrote, made safe for a confirmation
// question: visible characters only, no line breaks, separator dots or
// warning signs (so it can't fake the question's facts or warnings),
// short. For what a tool returns, writes or compares, use plainLine.
func oneLine(s string, max int) string {
	return plainLine(confirm.Clean(s), max)
}

// plainLine: visible characters on one line, short (values a tool returns,
// writes or compares: not altered beyond that).
func plainLine(s string, max int) string {
	s = textx.Visible(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

type MailSendIn struct {
	InAccount
	ID string `json:"id" jsonschema:"id of a draft in Drafts (from mail_draft_create or mail_draft_update)"`
}

type MailSendOut struct {
	Sent       bool   `json:"sent"`
	Recipients int    `json:"recipients"`
	Outside    int    `json:"outside_company"`
	Note       string `json:"note"`
}

type identity struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Email   string    `json:"email"`
	ReplyTo []address `json:"replyTo"`
}

func (t *Tools) mailSend(ctx context.Context, req *mcp.CallToolRequest, in MailSendIn) (*mcp.CallToolResult, MailSendOut, error) {
	tok, s, acct, err := t.mailSession(ctx)
	if err != nil {
		return nil, MailSendOut{}, err
	}
	mbs, err := t.mailboxes(ctx, tok, s, acct)
	if err != nil {
		return nil, MailSendOut{}, err
	}
	drafts, sent := byRole(mbs, "drafts"), byRole(mbs, "sent")
	es, err := t.getEmails(ctx, tok, s, acct, []string{in.ID}, 2000)
	if err != nil {
		return nil, MailSendOut{}, err
	}
	if len(es) == 0 || drafts == nil || !es[0].Keywords["$draft"] || !es[0].MailboxIDs[drafts.ID] {
		return nil, MailSendOut{}, fmt.Errorf("%q is not a draft in Drafts: only drafts can be sent", in.ID)
	}
	e := es[0]

	// The sender must be one of the person's own identities, and replies
	// may only go back to them.
	r, err := t.JMAP.Invoke(ctx, tok, s, mailUsing, jmap.Call{Method: "Identity/get", Args: map[string]any{"accountId": acct}})
	if err != nil {
		return nil, MailSendOut{}, err
	}
	var ids struct{ List []identity }
	_ = json.Unmarshal(r[0], &ids)
	if len(e.From) != 1 {
		return nil, MailSendOut{}, fmt.Errorf("the draft must have exactly one sender")
	}
	var idn *identity
	for i, x := range ids.List {
		if strings.EqualFold(x.Email, e.From[0].Email) {
			idn = &ids.List[i]
		}
	}
	if idn == nil {
		return nil, MailSendOut{}, fmt.Errorf("the draft's sender %s is not one of your sending addresses", e.From[0].Email)
	}
	own := func(a address) bool {
		return slices.ContainsFunc(ids.List, func(x identity) bool { return strings.EqualFold(x.Email, a.Email) })
	}
	for _, a := range e.ReplyTo {
		if !own(a) {
			return nil, MailSendOut{}, fmt.Errorf("the draft's Reply-To (%s) is not one of your addresses: replies would go elsewhere", a.Email)
		}
	}

	// Bcc: the mail server delivers copies without the Bcc header
	// (verified live 2026-11-25: an outside recipient's copy had none).

	// Recipients, as the mail server will send them (from the headers).
	type rcpt struct {
		field, email  string
		outside, new_ bool
	}
	var rs []rcpt
	seenAddr := map[string]bool{}
	for _, f := range []struct {
		name string
		list []address
	}{{"To", e.To}, {"Cc", e.Cc}, {"Bcc", e.Bcc}} {
		for _, a := range f.list {
			k := strings.ToLower(strings.TrimSpace(a.Email))
			if k == "" || seenAddr[k] {
				continue
			}
			seenAddr[k] = true
			rs = append(rs, rcpt{field: f.name, email: k, outside: !t.internal(ctx, k)})
		}
	}
	if len(rs) == 0 {
		return nil, MailSendOut{}, fmt.Errorf("the draft has no recipients")
	}
	if len(rs) > maxRecipients {
		return nil, MailSendOut{}, fmt.Errorf("at most %d recipients per mail (this draft has %d)", maxRecipients, len(rs))
	}
	// New: never written to before (no mail to them in Sent).
	if sent != nil {
		calls := make([]jmap.Call, len(rs))
		for i, x := range rs {
			calls[i] = jmap.Call{Method: "Email/query", Args: map[string]any{"accountId": acct, "limit": 1,
				"filter": map[string]any{"operator": "AND", "conditions": []any{
					map[string]any{"inMailbox": sent.ID},
					map[string]any{"operator": "OR", "conditions": []any{
						map[string]any{"to": x.email}, map[string]any{"cc": x.email}, map[string]any{"bcc": x.email}}},
				}}}}
		}
		rr, err := t.JMAP.Invoke(ctx, tok, s, mailUsing, calls...)
		for i := range rs {
			var q struct{ IDs []string }
			if err != nil || rr[i] == nil || json.Unmarshal(rr[i], &q) != nil {
				rs[i].new_ = true // unknown counts as new
				continue
			}
			rs[i].new_ = len(q.IDs) == 0
		}
	} else {
		for i := range rs {
			rs[i].new_ = true
		}
	}

	// What the person is asked, built only from the draft (values made
	// one-line and separator-free, so nothing in it can pose as part of
	// the question): the question first, then each fact once.
	fresh := 0
	outside := 0
	byField := map[string][]string{}
	for _, x := range rs {
		a := oneLine(x.email, 200)
		if x.outside {
			outside++
			a += " " + confirm.Outside
		}
		if x.new_ {
			fresh++
			a += " (never written to before)"
		}
		byField[x.field] = append(byField[x.field], a)
	}
	question := "Send this email?"
	from := "From " + oneLine(e.From[0].Email, 200)
	if accountOf(ctx) != "" {
		// From a shared mailbox: it goes out in the team's name.
		question = fmt.Sprintf("Send this email AS %s?", oneLine(e.From[0].Email, 80))
		from += " (the shared mailbox: in the team's name)"
	} else if me, _ := personOf(ctx); me.Email != "" && !strings.EqualFold(e.From[0].Email, me.Email) {
		question = fmt.Sprintf("Send this email FROM %s?", oneLine(e.From[0].Email, 80))
	}
	facts := []string{}
	for _, f := range []string{"To", "Cc", "Bcc"} {
		if len(byField[f]) > 0 {
			facts = append(facts, f+" "+strings.Join(byField[f], ", "))
		}
	}
	facts = append(facts, from, fmt.Sprintf("Subject %q", oneLine(e.Subject, 200)))
	if len(e.Attachments) > 0 {
		names := make([]string, len(e.Attachments))
		for i, a := range e.Attachments {
			names[i] = oneLine(a.Name, 80)
		}
		facts = append(facts, fmt.Sprintf("%d attachment%s: %s", len(names), map[bool]string{true: "s", false: ""}[len(names) > 1], strings.Join(names, ", ")))
	}
	if text, of := t.ownText(ctx, tok, s, acct, e); of != "" {
		facts = append(facts, fmt.Sprintf("Your text: %q (+ the quoted mail %s)", oneLine(text, 300), of))
	} else {
		facts = append(facts, fmt.Sprintf("Text begins: %q", oneLine(text, 300)))
	}
	if len(rs) > 10 {
		facts = append(facts, confirm.Warn(fmt.Sprintf("%d recipients", len(rs))))
	}
	me, _ := auth.Person(ctx)
	facts = append(facts, t.readOutside(me.Username))
	q := confirm.Q(question, facts...)
	bind := e.BlobID + "|" + idn.ID
	for _, x := range rs {
		bind += "|" + x.field + ":" + x.email
	}
	res, ok, err := t.confirm(ctx, req, q, bind)
	if err != nil || res != nil {
		return res, MailSendOut{}, err
	}
	if !ok {
		return nil, MailSendOut{}, fmt.Errorf("the person declined: nothing was sent, the draft is still in Drafts")
	}

	patch := map[string]any{"keywords/$draft": nil}
	if sent != nil {
		patch["mailboxIds/"+drafts.ID] = nil
		patch["mailboxIds/"+sent.ID] = true
	}
	r, err = t.JMAP.Invoke(ctx, tok, s, mailUsing, jmap.Call{Method: "EmailSubmission/set", Send: true, Args: map[string]any{
		"accountId":            acct,
		"create":               map[string]any{"s": map[string]any{"emailId": e.ID, "identityId": idn.ID}},
		"onSuccessUpdateEmail": map[string]any{"#s": patch},
	}})
	var subm struct {
		Created    map[string]struct{ ID string }                `json:"created"`
		NotCreated map[string]struct{ Type, Description string } `json:"notCreated"`
	}
	if err == nil {
		if r[0] == nil {
			err = fmt.Errorf("no answer to the submission")
		} else {
			_ = json.Unmarshal(r[0], &subm)
			if n, bad := subm.NotCreated["s"]; bad {
				err = fmt.Errorf("%s %s", n.Type, n.Description)
			} else if subm.Created["s"].ID == "" {
				err = fmt.Errorf("the submission wasn't confirmed")
			}
		}
	}
	if err != nil {
		slog.Warn("mail not sent", "user", me.Username, "error", err.Error())
		return nil, MailSendOut{}, fmt.Errorf("the mail server didn't send it: %v (the draft is still in Drafts)", err)
	}
	slog.Info("mail sent", "user", me.Username, "recipients", len(rs), "outside", outside, "new", fresh)
	note := "Sent with the person's confirmation; it is now in Sent."
	// Sent for sure; whether it also moved to Sent is a separate step.
	if after, err := t.getEmails(ctx, tok, s, acct, []string{e.ID}, 1); err == nil && len(after) == 1 && after[0].Keywords["$draft"] {
		note = "Sent with the person's confirmation, but the mail is still shown in Drafts: don't send it again."
	}
	return nil, MailSendOut{true, len(rs), outside, note}, nil
}

// ownText: the draft's text, without the quote mail_draft_create added
// when it was made as a reply, and which mail is quoted ("from X, <date>";
// "" when nothing was left out). A quote is left
// out only if it is exactly the replied-to message's, as quote() writes
// it (found in the draft's thread by its Message-ID): anything else that
// merely looks like a quote is shown as the person's text.
func (t *Tools) ownText(ctx context.Context, tok string, s *jmap.Session, acct string, e emailFull) (string, string) {
	text := toMessage(e, 2000).Text
	if len(e.InReplyTo) != 1 || e.ThreadID == "" {
		return text, ""
	}
	r, err := t.JMAP.Invoke(ctx, tok, s, mailUsing, jmap.Call{Method: "Thread/get", Args: map[string]any{"accountId": acct, "ids": []string{e.ThreadID}}})
	if err != nil {
		return text, ""
	}
	var th struct {
		List []struct {
			EmailIDs []string `json:"emailIds"`
		}
	}
	if json.Unmarshal(r[0], &th) != nil || len(th.List) != 1 {
		return text, ""
	}
	ids := th.List[0].EmailIDs
	if len(ids) > 100 {
		ids = ids[len(ids)-100:]
	}
	es, err := t.getEmails(ctx, tok, s, acct, ids, 6000)
	if err != nil {
		return text, ""
	}
	for _, o := range es {
		if len(o.MessageID) != 1 || o.MessageID[0] != e.InReplyTo[0] || o.ID == e.ID {
			continue
		}
		quoted := quote(toMessage(o, 6000))
		full, err := t.getEmails(ctx, tok, s, acct, []string{e.ID}, 6000+len(quoted)+maxBody)
		if err != nil || len(full) != 1 {
			return text, ""
		}
		body := toMessage(full[0], 6000+len(quoted)+maxBody).Text
		head, _, _ := strings.Cut(quoted, "\n")
		i := strings.LastIndex(body, head)
		if i < 0 || strings.Join(strings.Fields(body[i:]), " ") != strings.Join(strings.Fields(quoted), " ") {
			return text, ""
		}
		m := toMessage(o, 0)
		return strings.TrimSpace(body[:i]), "from " + oneLine(m.From, 120) + ", " + oneLine(m.Received, 25)
	}
	return text, ""
}
