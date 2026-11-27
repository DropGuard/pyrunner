// Package notify delivers best-effort desktop notifications about failed task
// runs. Only the daemon executes tasks, so only the daemon can observe their
// failures; the executor calls a Notifier at its two failure exits (spawn
// error, non-zero exit code). Delivery is best-effort by contract: no
// notification backend is guaranteed to exist (headless servers, CI), so a
// failed notification must never disturb the run's recorded state — callers
// log it once and move on.
package notify

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// appTitle is the summary line shown in every notification.
const appTitle = "pyrunner"

// sendTimeout bounds one notification attempt: a wedged backend (a dbus
// session that never answers, a cold PowerShell start) must not stall the
// executor beyond this.
const sendTimeout = 5 * time.Second

// ErrUnavailable reports that this system has no usable notification backend
// (e.g. notify-send is not installed). Callers log it once and stay silent
// afterwards, so a machine without a desktop stays quiet in normal operation.
var ErrUnavailable = errors.New("desktop notifications are unavailable on this system")

// Notifier delivers task-failure notifications. Implementations bound their
// own latency and are safe to call once per failing run.
type Notifier interface {
	NotifyFailure(jobName, reason string) error
}

// message renders the notification body shown for a failed run.
func message(jobName, reason string) string {
	return sanitize(fmt.Sprintf("task %q failed: %s", jobName, reason))
}

// sanitize replaces control characters with spaces: error strings may carry
// newlines or escape bytes, and backends that build string literals
// (AppleScript, PowerShell) cannot embed raw control characters.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}
