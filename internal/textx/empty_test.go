package textx

import (
	"errors"
	"testing"
)

// The file app creates new documents as 0-byte files: reading one says so
// plainly instead of "not a valid zip file".
func TestEmptyOfficeFile(t *testing.T) {
	for _, name := range []string{"a.docx", "a.xlsx", "a.pptx", "a.odt", "a.ods", "a.odp"} {
		if _, err := Extract(name, "", nil, false); !errors.Is(err, ErrEmptyOffice) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if s, err := Extract("a.txt", "text/plain", nil, false); err != nil || s != "" {
		t.Errorf("an empty text file is just empty: %q %v", s, err)
	}
}
