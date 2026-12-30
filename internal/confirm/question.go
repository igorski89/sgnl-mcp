package confirm

import (
	"strings"
)

// Questions read on one line: claude.ai and Claude Desktop show the
// message as one paragraph (line breaks dropped). So a question is the
// question first, in plain words, then its facts separated by Sep, each
// warning once, next to what it is about.

// Sep: between the facts of a question.
const Sep = " · "

// Outside: the mark next to an address outside the company.
const Outside = "⚠️ outside the company"

// ReadOutside: the warning after the assistant read mail from outside
// (when injected instructions would act).
const ReadOutside = "⚠️ Claude read mail from outside in the last 30 minutes, so check this is what you asked for."

// Warn: a warning fact.
func Warn(s string) string { return "⚠️ " + s }

// Q: the question with its facts: "Send this email? To … · From …".
// Empty facts are left out, and a warning given twice is shown once
// (other facts stay: two mails may read the same).
func Q(question string, facts ...string) string {
	var fs []string
	for _, f := range facts {
		f = strings.TrimSpace(f)
		if f != "" && !(strings.HasPrefix(f, "⚠️") && contains(fs, f)) {
			fs = append(fs, f)
		}
	}
	if len(fs) == 0 {
		return question
	}
	return question + " " + strings.Join(fs, Sep)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// Clean: a value someone else wrote (a subject, a name, a title, a mail
// excerpt), made unable to fake the question's structure: no line
// breaks, no separator dots, no warning signs. Callers still shorten it
// and drop invisible characters (textx.Visible).
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '·', '•', '‧', '∙', '⋅', '・', '･':
			return '.'
		case '⚠', '\uFE0F', '\uFE0E':
			return -1
		case '\n', '\r', '\t', '\v', '\f', '\u2028', '\u2029', '\u0085':
			return ' '
		}
		return r
	}, s)
}

// Strict: set by tests, so a question with a line break fails instead
// of being flattened.
var Strict bool

// Lines: a question written as lines (the question, then one fact per
// line; "- " items after a line ending in ":" belong to it) in the
// one-line form: "Question? fact · label: a; b · fact". Values in it must
// already be cleaned (Clean).
func Lines(m string) string {
	var parts []string
	open := false // the last part is a "label:" collecting items
	for _, l := range strings.FieldsFunc(m, func(r rune) bool { return r == '\n' || r == '\r' }) {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		item, isItem := strings.CutPrefix(l, "- ")
		switch {
		case isItem && open && strings.HasSuffix(parts[len(parts)-1], ":"):
			parts[len(parts)-1] += " " + strings.TrimSuffix(item, ".")
		case isItem && open:
			parts[len(parts)-1] += "; " + strings.TrimSuffix(item, ".")
		case isItem:
			parts = append(parts, strings.TrimSuffix(item, "."))
		default:
			open = strings.HasSuffix(l, ":")
			parts = append(parts, strings.TrimSuffix(l, "."))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if strings.HasSuffix(parts[0], "?") {
		return Q(parts[0], parts[1:]...)
	}
	return strings.Join(parts, Sep)
}

// flat: a question as the client will show it.
func flat(m string) string { return Lines(m) }
