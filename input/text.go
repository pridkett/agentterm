package input

import (
	"strings"

	"github.com/pridkett/agentterm/vt"
)

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// Text encodes literal UTF-8 text as a terminal sends it when typed or
// pasted. Line breaks (LF or CRLF) become CR, which is what the Enter key
// sends and what xterm sends for newlines in a paste. When paste is true and
// the program enabled bracketed paste (2004), the text is wrapped in
// CSI 200~ ... CSI 201~, and any end marker inside the text is removed so
// the paste cannot end early.
func Text(s string, paste bool, m vt.Modes) []byte {
	s = strings.ReplaceAll(s, "\r\n", "\r")
	s = strings.ReplaceAll(s, "\n", "\r")
	if !paste || !m.BracketedPaste {
		return []byte(s)
	}
	for strings.Contains(s, pasteEnd) {
		s = strings.ReplaceAll(s, pasteEnd, "")
	}
	return []byte(pasteStart + s + pasteEnd)
}
