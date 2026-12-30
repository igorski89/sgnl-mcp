package admin

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/igorski89/sgnl-mcp/internal/confirm"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Inbound mail waiting in AWS: SES stores what the company's addresses
// receive, a forwarder hands it to the mail server, and what it couldn't
// hand over (an outage) waits in a queue for 14 days. The gateway only
// invokes the operator's replay function (its key may do nothing else),
// with two fixed requests, and gets counts back: never addresses,
// subjects or content. Nothing from the model reaches the request.

// Replay: the operator's replay function in AWS Lambda.
type Replay struct {
	Function, Region string // a bare function name; e.g. eu-west-1
	KeyID, Secret    string // an AWS key that may only invoke Function
	HTTP             *http.Client
	Now              func() time.Time
	Endpoint         string // tests: instead of https://lambda.<Region>.amazonaws.com
}

var (
	lambdaName   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	lambdaRegion = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
)

// NewReplay: nil when none of the four are set; an error when only some
// are, or the name or region isn't plain.
func NewReplay(function, region, keyID, secret string) (*Replay, error) {
	set := 0
	for _, v := range []string{function, region, keyID, secret} {
		if v != "" {
			set++
		}
	}
	switch {
	case set == 0:
		return nil, nil
	case set < 4:
		return nil, errors.New("the mail replay needs all four of SGNL_MCP_MAIL_REPLAY_FUNCTION, _REGION, _AWS_ACCESS_KEY_ID and _AWS_SECRET_ACCESS_KEY")
	case !lambdaName.MatchString(function):
		return nil, errors.New("SGNL_MCP_MAIL_REPLAY_FUNCTION must be a bare function name (letters, digits, - and _), not an ARN")
	case !lambdaRegion.MatchString(region):
		return nil, errors.New("SGNL_MCP_MAIL_REPLAY_REGION must be a region such as eu-west-1")
	}
	return &Replay{Function: function, Region: region, KeyID: keyID, Secret: secret,
		HTTP: &http.Client{Timeout: replayHTTPTimeout}, Now: time.Now}, nil
}

// One replay run returns within about 55 s.
const (
	replayHTTPTimeout = 75 * time.Second
	replayCallTimeout = 90 * time.Second
)

// The only two requests the gateway sends.
var (
	reqStatus = []byte(`{"action":"status"}`)
	reqReplay = []byte(`{"action":"replay"}`)
)

var errReplayGone = errors.New("no answer from AWS in time: the replay may still be running. Look with mail_inbound_waiting in a minute before replaying again")

func (r *Replay) invoke(ctx context.Context, body []byte, out any) error {
	if !bytes.Equal(body, reqStatus) && !bytes.Equal(body, reqReplay) {
		return errors.New("the gateway doesn't send that to AWS")
	}
	base := r.Endpoint
	if base == "" {
		base = "https://lambda." + r.Region + ".amazonaws.com"
	}
	path := "/2015-03-31/functions/" + r.Function + "/invocations"
	req, err := http.NewRequestWithContext(ctx, "POST", base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Amz-Invocation-Type", "RequestResponse")
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	sigV4(req, body, r.KeyID, r.Secret, r.Region, "lambda", now())
	resp, err := r.HTTP.Do(req)
	if err != nil {
		if bytes.Equal(body, reqReplay) {
			return errReplayGone
		}
		if ctx.Err() != nil {
			return errors.New("no answer from AWS in time: try again in a moment")
		}
		return errors.New("couldn't reach AWS: try again in a moment")
	}
	defer resp.Body.Close()
	b, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == 403 || resp.StatusCode == 401:
		return fmt.Errorf("AWS refused the gateway's key (%d): ask whoever runs the instance to check the mail replay key", resp.StatusCode)
	case resp.StatusCode == 404:
		return errors.New("the mail replay function doesn't exist in AWS (404): ask whoever runs the instance")
	case resp.StatusCode == 429:
		return errors.New("AWS is busy with the replay function (429): a replay may already be running. Try again in a minute")
	case resp.StatusCode != 200:
		return fmt.Errorf("AWS answered %d: try again in a moment, or ask whoever runs the instance", resp.StatusCode)
	case resp.Header.Get("X-Amz-Function-Error") != "":
		// Its error text stays in its own logs: never shown or logged here.
		return errors.New("the mail replay function failed (its own AWS logs say why): ask whoever runs the instance")
	case rerr != nil:
		if bytes.Equal(body, reqReplay) {
			return errReplayGone
		}
		return errors.New("AWS's answer broke off: try again in a moment")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errors.New("the mail replay function gave an answer the gateway doesn't understand: ask whoever runs the instance")
	}
	return nil
}

// sigV4: AWS Signature Version 4 in the Authorization header, signing
// host, x-amz-date and the other x-amz-* and content-type headers.
func sigV4(req *http.Request, body []byte, keyID, secret, region, service string, t time.Time) {
	t = t.UTC()
	amz := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	req.Header.Set("X-Amz-Date", amz)
	hdr := map[string]string{"host": req.URL.Host}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || lk == "content-type" {
			hdr[lk] = strings.Join(strings.Fields(strings.Join(v, ",")), " ")
		}
	}
	names := make([]string, 0, len(hdr))
	for k := range hdr {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHdr strings.Builder
	for _, k := range names {
		canonHdr.WriteString(k + ":" + hdr[k] + "\n")
	}
	signed := strings.Join(names, ";")
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	sum := sha256.Sum256(body)
	canon := strings.Join([]string{req.Method, path, req.URL.RawQuery, canonHdr.String(), signed, hex.EncodeToString(sum[:])}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	ch := sha256.Sum256([]byte(canon))
	toSign := "AWS4-HMAC-SHA256\n" + amz + "\n" + scope + "\n" + hex.EncodeToString(ch[:])
	k := hmacSHA([]byte("AWS4"+secret), day)
	k = hmacSHA(k, region)
	k = hmacSHA(k, service)
	k = hmacSHA(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+keyID+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func hmacSHA(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

type replayStatus struct {
	Waiting  int `json:"waiting"`
	InFlight int `json:"in_flight"`
}

type replayRun struct {
	Delivered int            `json:"delivered"`
	Refused   int            `json:"refused"`
	Failed    int            `json:"failed"`
	Reasons   map[string]int `json:"reasons"`
	Stopped   *string        `json:"stopped"`
	More      bool           `json:"more"` // AWS's waiting and in_flight lag: not used
}

func (r *Replay) status(ctx context.Context) (replayStatus, error) {
	var s replayStatus
	err := r.invoke(ctx, reqStatus, &s)
	return s, err
}

// ---- mail_inbound_waiting

type InboundWaitingOut struct {
	Waiting  int    `json:"waiting" jsonschema:"inbound mails waiting in AWS to be handed to the mail server"`
	InFlight int    `json:"in_flight" jsonschema:"being handed over right now (by the forwarder or a replay)"`
	Note     string `json:"note"`
}

func mails(n int) string {
	if n == 1 {
		return "1 mail"
	}
	return fmt.Sprintf("%d mails", n)
}

func (t *Tools) inboundWaiting(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, InboundWaitingOut, error) {
	s, err := t.Replay.status(ctx)
	if err != nil {
		return nil, InboundWaitingOut{}, err
	}
	return nil, InboundWaitingOut{Waiting: max(s.Waiting, 0), InFlight: max(s.InFlight, 0), Note: waitingNote(s)}, nil
}

func waitingNote(s replayStatus) string {
	var n string
	if s.Waiting <= 0 {
		n = "No inbound mail is waiting in AWS: everything received so far was handed to the mail server."
	} else {
		n = fmt.Sprintf("%s received for the company's addresses couldn't be handed to the mail server (e.g. during an outage) and %s waiting in AWS; each is kept 14 days from its first failed delivery. Once the mail server is up again, mail_inbound_replay delivers them.",
			mails(s.Waiting), map[bool]string{true: "is", false: "are"}[s.Waiting == 1])
	}
	if s.InFlight > 0 {
		n += fmt.Sprintf(" %s being handed over right now; look again in a minute.", mails(s.InFlight))
	}
	return n
}

// ---- mail_inbound_replay

type InboundReplayOut struct {
	Delivered int            `json:"delivered" jsonschema:"handed to the mail server (no longer waiting)"`
	Refused   int            `json:"refused,omitempty" jsonschema:"the mail server refused every recipient for good (e.g. an unknown address); still waiting"`
	Failed    int            `json:"failed,omitempty" jsonschema:"not delivered this time; still waiting, tried again on the next replay"`
	Reasons   map[string]int `json:"reasons,omitempty" jsonschema:"why the failed ones failed: unreachable, login, temporary, missing, other"`
	Stopped   string         `json:"stopped,omitempty" jsonschema:"why the run ended early: unreachable, login, time (more are waiting: run again)"`
	More      bool           `json:"more" jsonschema:"more are waiting that this run didn't get to: run again"`
	Waiting   int            `json:"still_waiting" jsonschema:"of the mail this run tried, how much is still waiting (refused + failed); with more, there is other mail besides"`
	Note      string         `json:"note"`
}

var reasonWords = []struct{ key, words string }{
	{"unreachable", "the mail server couldn't be reached"},
	{"login", "the mail server refused the relay's login"},
	{"temporary", "the mail server said try later"},
	{"missing", "the stored mail is missing in AWS"},
	{"other", "other reasons"},
}

func (t *Tools) inboundReplay(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, InboundReplayOut, error) {
	s, err := t.Replay.status(ctx)
	if err != nil {
		return nil, InboundReplayOut{}, err
	}
	if s.Waiting <= 0 {
		return nil, InboundReplayOut{Note: "Nothing to replay. " + waitingNote(s)}, nil
	}
	q := confirm.Q("Deliver the inbound mail waiting in AWS to the mail server now?",
		mails(s.Waiting)+" waiting",
		map[bool]string{true: fmt.Sprintf("%s being handed over already", mails(s.InFlight))}[s.InFlight > 0],
		"one run takes up to a minute",
		"mail the server refuses stays waiting")
	res, ok, err := t.Ask.Ask(ctx, req, q, "inbound-replay|"+t.Replay.Function)
	if err != nil || res != nil {
		return res, InboundReplayOut{}, err
	}
	if !ok {
		return nil, InboundReplayOut{}, errDecl
	}
	var r replayRun
	if err := t.Replay.invoke(ctx, reqReplay, &r); err != nil {
		return nil, InboundReplayOut{}, err
	}
	return nil, replayOut(r), nil
}

func replayOut(r replayRun) InboundReplayOut {
	o := InboundReplayOut{Delivered: max(r.Delivered, 0), Refused: max(r.Refused, 0), Failed: max(r.Failed, 0),
		More: r.More}
	// From this run, not AWS's queue counters: those lag up to a minute.
	o.Waiting = o.Refused + o.Failed
	// Only the known reasons, by name; anything else counts as other.
	for k, n := range r.Reasons {
		if n <= 0 {
			continue
		}
		if !slicesHasKey(k) {
			k = "other"
		}
		if o.Reasons == nil {
			o.Reasons = map[string]int{}
		}
		o.Reasons[k] += n
	}
	if r.Stopped != nil {
		switch *r.Stopped {
		case "unreachable", "login", "time":
			o.Stopped = *r.Stopped
		default:
			o.Stopped = "other"
		}
	}
	note := []string{fmt.Sprintf("Delivered %s to the mail server.", mails(o.Delivered))}
	if o.Refused > 0 {
		note = append(note, fmt.Sprintf("The mail server refused %s for every recipient (e.g. an address that doesn't exist): %s still waiting, and replaying won't change that.",
			mails(o.Refused), map[bool]string{true: "it's", false: "they're"}[o.Refused == 1]))
	}
	if o.Failed > 0 {
		var why []string
		for _, w := range reasonWords {
			if n := o.Reasons[w.key]; n > 0 {
				why = append(why, fmt.Sprintf("%s: %d", w.words, n))
			}
		}
		s := fmt.Sprintf("%s not delivered this time", mails(o.Failed))
		if len(why) > 0 {
			s += " (" + strings.Join(why, "; ") + ")"
		}
		note = append(note, s+"; still waiting, tried again on the next replay.")
	}
	switch o.Stopped {
	case "unreachable":
		note = append(note, "Stopped early: AWS can't reach the mail server, so it's still down or not reachable from outside. Replay again once it's up (ops_apps, ops_alerts).")
	case "login":
		note = append(note, "Stopped early: the mail server refused the relay's login: ask whoever runs the instance (the relay account's password or its permission to relay).")
	case "other":
		note = append(note, "Stopped early, for a reason the gateway doesn't know: ask whoever runs the instance.")
	}
	if o.More {
		note = append(note, "More are waiting that this run didn't get to: run mail_inbound_replay again (the admin confirms each run).")
	}
	w := fmt.Sprintf("Still waiting of what this run tried: %d.", o.Waiting)
	if o.More {
		w = fmt.Sprintf("Still waiting of what this run tried: %d, plus the mail it didn't get to.", o.Waiting)
	}
	note = append(note, w, "(mail_inbound_waiting's count lags up to a minute behind a run.) Done with the admin's confirmation.")
	o.Note = strings.Join(note, " ")
	return o
}

func slicesHasKey(k string) bool {
	for _, w := range reasonWords {
		if w.key == k {
			return true
		}
	}
	return false
}
