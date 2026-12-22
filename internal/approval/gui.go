package approval

import "strings"

// GUI shows a native dialog: /usr/bin/osascript on macOS; on Linux zenity or
// kdialog, found only in root-owned system directories.
type GUI struct{}

// zenityArgs shows d as Pango markup (escaped by Dialog.Pango) with Deny
// focused by default; the text is one argv element. --icon-name works on
// zenity 3 and 4 (--icon exists only from 4.0).
func zenityArgs(d Dialog) []string {
	return []string{"--question", "--title=keyhole", "--icon-name=dialog-warning", "--no-wrap", "--default-cancel",
		"--ok-label=Allow", "--cancel-label=Deny", "--text=" + d.Pango()}
}

// kdialogArgs shows d as Qt rich text (escaped by Dialog.Qt) in the warning
// variant; kdialog has no option to default to No.
func kdialogArgs(d Dialog) []string {
	return []string{"--title", "keyhole", "--warningyesno", d.Qt(), "--yes-label", "Allow", "--no-label", "Deny"}
}

// osascriptArgs shows d as an alert: the headline in bold, the rows and
// warnings (alertDetails) under it. Both are argv items, never part of the
// script source.
func osascriptArgs(d Dialog) []string {
	details := d.alertDetails()
	return []string{
		"-e", "on run argv",
		"-e", `display alert (item 1 of argv) message (item 2 of argv) as warning buttons {"Deny","Allow"} default button "Deny" cancel button "Deny"`,
		"-e", "end run",
		"--", d.Headline, details,
	}
}

// alertDetails renders the rows and warnings for a macOS alert, which uses a
// proportional font and drops leading spaces: each row is "Label: value",
// each further value "• value", so no value can pass for a row.
func (d Dialog) alertDetails() string {
	var lines []string
	for _, r := range d.Rows {
		for i, v := range r.Values {
			if i == 0 {
				lines = append(lines, r.Label+": "+v)
			} else {
				lines = append(lines, "• "+v)
			}
		}
	}
	if len(d.Warnings) > 0 {
		lines = append(lines, "")
	}
	for _, w := range d.Warnings {
		lines = append(lines, "⚠ "+w)
	}
	return strings.Join(lines, "\n")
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
