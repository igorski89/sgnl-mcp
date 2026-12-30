package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/igorski89/sgnl-mcp/internal/confirm"
)

// AWS's own SigV4 example (aws-sig-v4-test-suite, get-vanilla).
func TestSigV4Vector(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://example.amazonaws.com/", nil)
	sigV4(req, nil, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service",
		time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestNewReplay(t *testing.T) {
	if r, err := NewReplay("", "", "", ""); r != nil || err != nil {
		t.Fatal("unset: no replay, no error")
	}
	for _, c := range [][4]string{
		{"fn", "eu-west-1", "AKIDEXAMPLE", ""},
		{"arn:aws:lambda:eu-west-1:1:function:fn", "eu-west-1", "k", "s"},
		{"fn/../x", "eu-west-1", "k", "s"},
		{"fn", "evil.example/x", "k", "s"},
	} {
		if r, err := NewReplay(c[0], c[1], c[2], c[3]); r != nil || err == nil {
			t.Errorf("%q: want an error", c)
		}
	}
	if r, err := NewReplay("x-ses-replayer", "eu-west-1", "k", "s"); err != nil || r == nil || r.Function != "x-ses-replayer" {
		t.Fatal(r, err)
	}
}

// fakeLambda: the replay function: checks the signed request, answers
// status and replay as given.
type fakeLambda struct {
	mu       sync.Mutex
	bodies   []string
	status   string // JSON
	replay   string // JSON
	code     int
	funcErr  bool
	replayed int
}

func newFakeLambda(t *testing.T) (*fakeLambda, *Replay) {
	f := &fakeLambda{status: `{"waiting":7,"in_flight":0}`, code: 200,
		replay: `{"delivered":5,"refused":1,"failed":1,"reasons":{"unreachable":0,"login":0,"temporary":1,"missing":0,"other":0},"stopped":null,"more":false,"waiting":2,"in_flight":0}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		a := r.Header.Get("Authorization")
		if r.Method != "POST" || r.URL.Path != "/2015-03-31/functions/x-ses-replayer/invocations" ||
			!strings.HasPrefix(a, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/") || !strings.Contains(a, "/eu-west-1/lambda/aws4_request") ||
			r.Header.Get("X-Amz-Date") == "" {
			w.WriteHeader(403)
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.bodies = append(f.bodies, string(b))
		if f.funcErr {
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
			io.WriteString(w, `{"errorMessage":"boom for someone@else.example"}`)
			return
		}
		if f.code != 200 {
			w.WriteHeader(f.code)
			return
		}
		switch string(b) {
		case `{"action":"status"}`:
			io.WriteString(w, f.status)
		case `{"action":"replay"}`:
			f.replayed++
			io.WriteString(w, f.replay)
		default:
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(srv.Close)
	return f, &Replay{Function: "x-ses-replayer", Region: "eu-west-1", KeyID: "AKIDEXAMPLE", Secret: "secret",
		HTTP: srv.Client(), Endpoint: srv.URL, Now: time.Now}
}

func (f *fakeLambda) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeLambda) runs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.replayed
}

func (f *fakeLambda) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.bodies)
}

func toolNames(t *testing.T, at *Tools) []string {
	cs, _ := wsession(t, at, yes)
	r, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var n []string
	for _, x := range r.Tools {
		if strings.HasPrefix(x.Name, "mail_inbound") {
			n = append(n, x.Name)
		}
	}
	return n
}

func TestInboundToolsOnlyWithReplay(t *testing.T) {
	_, read, _ := newFake(t)
	_, rp := newFakeLambda(t)
	if n := toolNames(t, &Tools{API: read}); n != nil {
		t.Errorf("unset: %v", n)
	}
	if n := toolNames(t, &Tools{API: read, Replay: rp}); !slices.Equal(n, []string{"mail_inbound_waiting"}) {
		t.Errorf("no asker: %v", n)
	}
	if n := toolNames(t, &Tools{API: read, Replay: rp, Ask: &confirm.Asker{}}); !slices.Equal(n, []string{"mail_inbound_replay", "mail_inbound_waiting"}) {
		t.Errorf("with asker: %v", n)
	}
	if timeoutFor("mail_inbound_replay") <= replayHTTPTimeout || timeoutFor("admin_users") != callTimeout {
		t.Error("the replay call needs more time than its HTTP request")
	}
}

func TestInboundWaiting(t *testing.T) {
	_, read, _ := newFake(t)
	f, rp := newFakeLambda(t)
	cs, _ := wsession(t, &Tools{API: read, Replay: rp}, yes)
	txt, isErr := call(t, cs, "mail_inbound_waiting", nil)
	if isErr || !strings.Contains(txt, `"waiting":7`) || !strings.Contains(txt, "7 mails received") || !strings.Contains(txt, "mail_inbound_replay") {
		t.Fatalf("%v %s", isErr, txt)
	}
	f.set(func() { f.status = `{"waiting":0,"in_flight":2}` })
	txt, _ = call(t, cs, "mail_inbound_waiting", nil)
	if !strings.Contains(txt, "No inbound mail is waiting") || !strings.Contains(txt, "2 mails being handed over") {
		t.Fatal(txt)
	}
	if s := f.sent(); !slices.Equal(s, []string{`{"action":"status"}`, `{"action":"status"}`}) {
		t.Fatal(s)
	}
}

func TestInboundReplay(t *testing.T) {
	_, read, _ := newFake(t)
	f, rp := newFakeLambda(t)
	at := &Tools{API: read, Replay: rp, Ask: &confirm.Asker{}}

	// Declined: no replay.
	cs, asked := wsession(t, at, no)
	if _, isErr := call(t, cs, "mail_inbound_replay", nil); !isErr || f.runs() != 0 {
		t.Fatal("declined, but replayed")
	}
	if len(*asked) != 1 || (*asked)[0].Message != "Deliver the inbound mail waiting in AWS to the mail server now? 7 mails waiting · one run takes up to a minute · mail the server refuses stays waiting" {
		t.Fatalf("%+v", *asked)
	}

	cs, asked = wsession(t, at, yes)
	txt, isErr := call(t, cs, "mail_inbound_replay", nil)
	if isErr || f.runs() != 1 {
		t.Fatalf("%v %s", isErr, txt)
	}
	for _, w := range []string{`"delivered":5`, `"refused":1`, `"failed":1`, `"still_waiting":2`, `"more":false`, "Delivered 5 mails", "refused 1 mail for every recipient",
		"1 mail not delivered this time (the mail server said try later: 1)", "Still waiting of what this run tried: 2."} {
		if !strings.Contains(txt, w) {
			t.Errorf("missing %q in %s", w, txt)
		}
	}
	if s := f.sent(); !slices.Equal(s[len(s)-2:], []string{`{"action":"status"}`, `{"action":"replay"}`}) {
		t.Fatal(s)
	}

	// More to do, stopped early, unknown names: plain words, known names only.
	f.set(func() {
		f.replay = `{"delivered":40,"refused":0,"failed":3,"reasons":{"unreachable":3,"x@y.example":2},"stopped":"time","more":true,"waiting":60,"in_flight":0}`
	})
	txt, _ = call(t, cs, "mail_inbound_replay", nil)
	if !strings.Contains(txt, "run mail_inbound_replay again") || !strings.Contains(txt, `"still_waiting":3`) || !strings.Contains(txt, "plus the mail it didn't get to") || !strings.Contains(txt, `"stopped":"time"`) || strings.Contains(txt, "x@y") || !strings.Contains(txt, `"other":2`) {
		t.Fatal(txt)
	}
	f.set(func() {
		f.replay = `{"delivered":0,"refused":0,"failed":0,"reasons":{},"stopped":"unreachable","more":false,"waiting":7,"in_flight":0}`
	})
	txt, _ = call(t, cs, "mail_inbound_replay", nil)
	if !strings.Contains(txt, "AWS can't reach the mail server") {
		t.Fatal(txt)
	}
	f.set(func() { f.replay = `{"delivered":0,"stopped":"something new","waiting":7}` })
	if txt, _ = call(t, cs, "mail_inbound_replay", nil); !strings.Contains(txt, `"stopped":"other"`) {
		t.Fatal(txt)
	}

	// Nothing waiting: not asked, no replay.
	f.set(func() { f.status = `{"waiting":0,"in_flight":0}` })
	n, before := len(*asked), f.runs()
	txt, isErr = call(t, cs, "mail_inbound_replay", nil)
	if isErr || len(*asked) != n || f.runs() != before || !strings.Contains(txt, "Nothing to replay") {
		t.Fatalf("%v %s", isErr, txt)
	}
}

func TestInboundErrorsSayLittle(t *testing.T) {
	_, read, _ := newFake(t)
	f, rp := newFakeLambda(t)
	cs, _ := wsession(t, &Tools{API: read, Replay: rp, Ask: &confirm.Asker{}}, yes)
	f.set(func() { f.funcErr = true })
	txt, isErr := call(t, cs, "mail_inbound_waiting", nil)
	if !isErr || strings.Contains(txt, "someone@") || !strings.Contains(txt, "replay function failed") {
		t.Fatal(txt)
	}
	f.set(func() { f.funcErr = false })
	for code, want := range map[int]string{403: "refused the gateway's key", 404: "doesn't exist", 429: "may already be running", 500: "AWS answered 500"} {
		f.set(func() { f.code = code })
		if txt, isErr := call(t, cs, "mail_inbound_replay", nil); !isErr || !strings.Contains(txt, want) {
			t.Errorf("%d: %s", code, txt)
		}
	}
	f.set(func() { f.code = 200 })
	f.set(func() { f.status = `not json` })
	if txt, isErr := call(t, cs, "mail_inbound_waiting", nil); !isErr || !strings.Contains(txt, "doesn't understand") {
		t.Error(txt)
	}
	// Wrong key: AWS's 403.
	rp.KeyID = "OTHER"
	if txt, _ := call(t, cs, "mail_inbound_waiting", nil); !strings.Contains(txt, "refused the gateway's key") {
		t.Error(txt)
	}
	// Only the two fixed requests.
	if err := rp.invoke(context.Background(), []byte(`{"action":"replay","drop_refused":true}`), &struct{}{}); err == nil {
		t.Error("sent a request that isn't one of the two")
	}
	for _, b := range f.sent() {
		var m map[string]any
		json.Unmarshal([]byte(b), &m)
		if len(m) != 1 {
			t.Errorf("sent %s", b)
		}
	}
}

// A replay whose answer doesn't come back in time: never "try again" blindly.
func TestReplayTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "replay") {
			time.Sleep(300 * time.Millisecond)
		}
		io.WriteString(w, `{"waiting":1}`)
	}))
	defer srv.Close()
	rp := &Replay{Function: "f", Region: "eu-west-1", KeyID: "k", Secret: "s", Endpoint: srv.URL, HTTP: &http.Client{Timeout: 50 * time.Millisecond}}
	var r replayRun
	if err := rp.invoke(context.Background(), reqReplay, &r); err != errReplayGone {
		t.Fatal(err)
	}
}
