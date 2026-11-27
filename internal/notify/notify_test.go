package notify

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestMessageFormatting pins the notification body users see on a failure.
func TestMessageFormatting(t *testing.T) {
	assert.Equal(t, `task "backup" failed: exit code 2`, message("backup", "exit code 2"))
}

// TestMessageSanitizesControlCharacters checks that error strings carrying
// newlines or other control bytes never reach the backends that build string
// literals (AppleScript, PowerShell).
func TestMessageSanitizesControlCharacters(t *testing.T) {
	assert.Equal(t, `task "x" failed: a b c`, message("x", "a\nb\tc"))
	assert.Equal(t, `task "x" failed: tail end`, message("x", "tail\x7fend"))
}
