//go:build darwin

package notify

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// desktopNotifier posts notifications via osascript, present on every macOS
// system. No availability check is needed; a failure (e.g. no GUI session)
// is returned to the caller as-is.
type desktopNotifier struct{}

// Desktop returns the platform's notification backend.
func Desktop() Notifier { return desktopNotifier{} }

func (desktopNotifier) NotifyFailure(jobName, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "osascript", "-e", darwinScript(jobName, reason)).Run()
}

// darwinScript builds the AppleScript for one notification. Pure function so
// the quoting below stays testable on every platform.
func darwinScript(jobName, reason string) string {
	return fmt.Sprintf("display notification %s with title %s",
		appleQuote(message(jobName, reason)), appleQuote(appTitle))
}

// appleQuote renders s as an AppleScript string literal. AppleScript
// interprets exactly two characters inside double quotes — the quote itself
// and the backslash — so those are the only escapes needed.
func appleQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
