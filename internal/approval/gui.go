package approval

import (
	"context"
	"errors"
	"html"
	"os/exec"
	"strings"
)

// GUI shows a native dialog (osascript on macOS, zenity or kdialog on Linux).
type GUI struct{}

// zenityArgs: no markup, Cancel focused by default, text as one argv element.
func zenityArgs(msg string) []string {
	return []string{"--question", "--title=keyhole", "--no-markup", "--no-wrap", "--default-cancel", "--text=" + msg}
}

// kdialogArgs uses the warning variant; kdialog has no option to default to No.
func kdialogArgs(msg string) []string {
	return []string{"--title", "keyhole", "--warningyesno", kdialogText(msg)}
}

// kdialogText renders msg literally: kdialog treats HTML-looking text as rich
// text, so everything is escaped and wrapped explicitly.
func kdialogText(msg string) string {
	return "<qt>" + strings.ReplaceAll(html.EscapeString(msg), "\n", "<br>") + "</qt>"
}

// osascriptArgs passes msg as argv; it is never part of the script source.
func osascriptArgs(msg string) []string {
	return []string{
		"-e", "on run argv",
		"-e", `display dialog (item 1 of argv) with title "keyhole" buttons {"Deny","Allow"} default button "Deny" cancel button "Deny"`,
		"-e", "end run",
		"--", msg,
	}
}

// parseOsascript interprets osascript output. Cancel (-128) means deny.
func parseOsascript(out string, runErr error) (bool, error) {
	if runErr != nil {
		if strings.Contains(runErr.Error(), "-128") || strings.Contains(out, "-128") {
			return false, nil
		}
		return false, runErr
	}
	return strings.Contains(out, "button returned:Allow"), nil
}

// runDialog runs a dialog command; exit codes in denyCodes mean deny, 0 allow.
func runDialog(ctx context.Context, name string, args []string, denyCodes ...int) (bool, error) {
	err := exec.CommandContext(ctx, name, args...).Run()
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		for _, c := range denyCodes {
			if ee.ExitCode() == c {
				return false, nil
			}
		}
	}
	return false, err
}
