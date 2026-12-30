package admin

// cutQ: a question is one line now (clients drop line breaks), so its
// "first line" and "the rest" are the whole question.
func cutQ(q string) (string, string, bool) { return q, q, true }
