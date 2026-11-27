//go:build darwin

package notify

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestAppleScriptQuoting verifies the two escapes AppleScript needs inside
// double quotes survive the round trip.
func TestAppleScriptQuoting(t *testing.T) {
	assert.Equal(t, `"plain"`, appleQuote("plain"))
	assert.Equal(t, `"say \"hi\""`, appleQuote(`say "hi"`))
	assert.Equal(t, `"back\\slash"`, appleQuote(`back\slash`))
}

// TestDarwinScriptShape checks the assembled AppleScript for a failing task.
func TestDarwinScriptShape(t *testing.T) {
	script := darwinScript("backup", "exit code 2")
	assert.Equal(t, `display notification "task \"backup\" failed: exit code 2" with title "pyrunner"`, script)
}
