package office

import (
	"errors"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/textx"
)

// A 0-byte document (made in the file app, never saved in its editor) is
// refused with a plain reason, before anything is changed.
func TestEditEmptyOfficeFile(t *testing.T) {
	if _, _, err := EditDocx(nil, "more", nil); !errors.Is(err, textx.ErrEmptyOffice) {
		t.Errorf("docx: %v", err)
	}
	if _, _, err := EditXlsx([]byte{}, []XlsxEdit{{}}); !errors.Is(err, textx.ErrEmptyOffice) {
		t.Errorf("xlsx: %v", err)
	}
}
