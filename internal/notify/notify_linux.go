//go:build !windows && !darwin

package notify

import (
	"context"
	"os/exec"
)

// desktopNotifier posts notifications via notify-send (libnotify), the
// standard mechanism on Linux and the BSD desktops. Arguments go straight
// into argv, so no shell is involved and the message needs no quoting.
type desktopNotifier struct{}

// Desktop returns the platform's notification backend. Availability is
// checked per call, not at startup — the daemon may begin failing jobs
// before a desktop session exists, and must still degrade gracefully.
func Desktop() Notifier { return desktopNotifier{} }

func (desktopNotifier) NotifyFailure(jobName, reason string) error {
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	return exec.CommandContext(ctx, bin, appTitle, message(jobName, reason)).Run()
}
