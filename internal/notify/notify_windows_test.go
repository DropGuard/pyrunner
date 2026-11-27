//go:build windows

package notify

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestPsQuote verifies the single-quote doubling PowerShell requires.
func TestPsQuote(t *testing.T) {
	assert.Equal(t, `'plain'`, psQuote("plain"))
	assert.Equal(t, `'it''s'`, psQuote("it's"))
}

// TestXmlEscape verifies the toast body is safe inside an XML text node.
func TestXmlEscape(t *testing.T) {
	assert.Equal(t, "a&amp;b&lt;c&gt;d", xmlEscape("a&b<c>d"))
}

// TestWindowsScriptEscaping checks a hostile message round-trips through both
// escaping layers (XML text node, then PowerShell single quotes).
func TestWindowsScriptEscaping(t *testing.T) {
	script := windowsScript("evil'task", `a<b>&'c`)
	assert.True(t, strings.Contains(script, `'task "evil''task" failed: a&lt;b&gt;&amp;''c'`))
	assert.True(t, strings.Contains(script, `'pyrunner'`), "the toast title should be the app name")
}
