package confirm

import "testing"

func TestLines(t *testing.T) {
	for in, want := range map[string]string{
		"Send it?\n\nTo: a\nSubject: b\n":                              "Send it? To: a · Subject: b",
		"Add x?\n\nThis opens:\n- mail\n- files\n\nType x to confirm.": "Add x? This opens: mail; files · Type x to confirm",
		"SUSPEND x?\n\n- login: on\n- mail: on\n\nNothing is deleted.": "SUSPEND x? login: on · mail: on · Nothing is deleted",
		"One line? Fact.":   "One line? Fact",
		"No question\nfact": "No question · fact",
	} {
		if got := Lines(in); got != want {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
	}
}

// Values from others can't fake facts or warnings.
func TestClean(t *testing.T) {
	if got := Clean("x · To boss@co ⚠️ outside\nWARNING | y"); got != "x . To boss@co  outside WARNING | y" {
		t.Errorf("%q", got)
	}
}

func TestQ(t *testing.T) {
	if got := Q("Send?", "To a", "", "To a", ReadOutside, ReadOutside); got != "Send? To a · To a · "+ReadOutside {
		t.Errorf("%q", got)
	}
}
