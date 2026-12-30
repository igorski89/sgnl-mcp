package admin

import (
	"os"
	"testing"

	"github.com/igorski89/sgnl-mcp/internal/confirm"
)

// Every question asked in these tests must read on one line.
func TestMain(m *testing.M) {
	confirm.Strict = true
	os.Exit(m.Run())
}
