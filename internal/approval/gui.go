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

// alertScript shows an NSAlert (AppleScriptObjC): the headline (item 1 of
// argv) as its bold message, the details (item 2) in a monospace text view
// that never wraps and scrolls both ways, so leading spaces stay and a long
// value cannot wrap into what looks like a row. Deny is the first button, so
// Return picks it, and Escape is bound to it too. Allow prints
// "button returned:Allow"; Deny raises -128 like display dialog. The text is
// only ever argv, never part of this source.
const alertScript = `use framework "AppKit"
use scripting additions
on run argv
	set details to item 2 of argv
	set n to count paragraphs of details
	if n > 28 then set n to 28
	set h to n * 15 + 12
	set app to current application's NSApplication's sharedApplication()
	app's setActivationPolicy:(current application's NSApplicationActivationPolicyAccessory)
	app's activateIgnoringOtherApps:true
	set alert to current application's NSAlert's alloc()'s init()
	alert's setAlertStyle:(current application's NSAlertStyleWarning)
	alert's setMessageText:(item 1 of argv)
	alert's setInformativeText:"keyhole"
	set deny to alert's addButtonWithTitle:"Deny"
	deny's setKeyEquivalent:(character id 27)
	alert's addButtonWithTitle:"Allow"
	set tv to current application's NSTextView's alloc()'s initWithFrame:(current application's NSMakeRect(0, 0, 640, h))
	tv's setEditable:false
	tv's setSelectable:true
	tv's setFont:(current application's NSFont's monospacedSystemFontOfSize:12 weight:0)
	tv's setString:details
	tv's setHorizontallyResizable:true
	tv's setMaxSize:(current application's NSMakeSize(1.0E+7, 1.0E+7))
	tv's textContainer()'s setWidthTracksTextView:false
	tv's textContainer()'s setContainerSize:(current application's NSMakeSize(1.0E+7, 1.0E+7))
	set sv to current application's NSScrollView's alloc()'s initWithFrame:(current application's NSMakeRect(0, 0, 640, h))
	sv's setHasVerticalScroller:true
	sv's setHasHorizontalScroller:true
	sv's setBorderType:(current application's NSBezelBorder)
	sv's setDocumentView:tv
	alert's setAccessoryView:sv
	alert's |window|()'s setLevel:(current application's NSFloatingWindowLevel)
	set r to alert's runModal()
	if r = (current application's NSAlertSecondButtonReturn) then return "button returned:Allow"
	error "User canceled." number -128
end run`

// osascriptArgs runs alertScript with the headline and macDetails as argv.
func osascriptArgs(d Dialog) []string {
	return []string{"-e", alertScript, "--", d.Headline, d.macDetails()}
}

// macDetails renders the macOS text view: warnings first, so they show
// without scrolling, then the rows aligned as in Plain. The view keeps
// leading spaces and never wraps, so no value can start a line.
func (d Dialog) macDetails() string {
	var s strings.Builder
	for _, w := range d.Warnings {
		s.WriteString("⚠ " + w + "\n")
	}
	if len(d.Warnings) > 0 {
		s.WriteString("\n")
	}
	_, rows, _ := strings.Cut(d.Plain(), "\n\n")
	rows, _, _ = strings.Cut(rows, "\n\n")
	return s.String() + rows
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
