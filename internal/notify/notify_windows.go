//go:build windows

package notify

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// appID is the AppUserModelID the toast is attributed to. Windows only
// renders toasts for registered AUMIDs, so we borrow the well-known
// powershell.exe AUMID (present on every Windows install) instead of
// requiring the user to register one.
const appID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

// desktopNotifier raises toast notifications through PowerShell's WinRT
// ToastNotificationManager — the only built-in mechanism reachable without a
// compiled helper. Best-effort by nature: server SKUs and stripped-down
// setups reject toasts, and the error flows back to the caller (logged once).
type desktopNotifier struct{}

// Desktop returns the platform's notification backend.
func Desktop() Notifier { return desktopNotifier{} }

func (desktopNotifier) NotifyFailure(jobName, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
		windowsScript(jobName, reason)).Run()
}

// windowsScript builds the PowerShell snippet raising one toast. Pure
// function so the escaping below stays testable on every platform.
func windowsScript(jobName, reason string) string {
	return fmt.Sprintf(`[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null
$template = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$texts = $template.GetElementsByTagName('text')
$texts.Item(0).AppendChild($template.CreateTextNode(%s)) > $null
$texts.Item(1).AppendChild($template.CreateTextNode(%s)) > $null
$toast = [Windows.UI.Notifications.ToastNotification]::new($template)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier(%s).Show($toast)`,
		psQuote(xmlEscape(appTitle)),
		psQuote(xmlEscape(message(jobName, reason))),
		psQuote(appID),
	)
}

// psQuote renders s as a single-quoted PowerShell string. The only character
// PowerShell interprets inside single quotes is the quote itself, escaped by
// doubling.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// xmlEscape escapes the characters with special meaning inside an XML text
// node; the toast template body is XML.
func xmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
