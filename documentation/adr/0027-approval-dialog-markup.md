# 0027. Approval dialog rendered with escaped markup

Status: Accepted

## Context

0005 renders the approval dialog without markup: one block of same-size plain text with No/Yes buttons. Users found it hard to read, with no main point, and the buttons did not say what they do. A dialog that is hard to read is easy to approve without reading, which weakens the gate it exists for.

## Decision

- The dialog leads with a large bold question, `Allow "<server>" to start?` (`... with secrets?` when the server has references), then label/value rows with monospace values and the warnings. On Linux the warnings are bold and always follow the rows. The buttons are Allow and Deny; Deny stays the default on zenity and macOS.
- zenity shows Pango markup and kdialog Qt rich text. macOS shows an `NSAlert` (AppleScriptObjC in `/usr/bin/osascript`) with the question as its message and the details in a monospace text view that never wraps and scrolls both ways, warnings first so they show without scrolling. `display alert` and `display dialog` wrap long values and drop leading spaces, so a value could start a line that looks like a row. The script is constant; the question and details are passed only as argv.
- Every dynamic part is cleaned exactly as 0005 says (printable runes only, values and lists truncated, a warning when anything is hidden), then escaped for the tool's format just before rendering: Pango escapes `& < > ' "`, Qt uses HTML escaping and keeps leading, trailing and repeated spaces in values as `&nbsp;`. Escaping happens only in the renderers, over every part, including fixed labels.
- On KDE (`XDG_CURRENT_DESKTOP` names `KDE`) kdialog is preferred to zenity when installed. Both come only from the root-owned lookup of 0005, so the order is not a trust decision.

This amends 0005's "rendered without markup".

## Consequences

The gate now depends on the escaping being complete: a value that reached a renderer unescaped could restyle or hide a warning. Tests feed markup and entity payloads through every field of every renderer and require them to appear escaped, with every warning after the rows (before them in the macOS text view, where no value can start a line). A new field, renderer or dialog tool needs the same tests. kdialog has no option for a default button, so its default is whatever KDE picks.
