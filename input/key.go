// Package input turns an agent's key, text and mouse requests into the bytes
// a real terminal (xterm or kitty with default settings) would send to the
// program, honoring the modes the program has set.
//
// # Key names
//
// A key name is an optional list of modifiers followed by a key, joined with
// "+": "enter", "ctrl+c", "alt+x", "shift+tab", "ctrl+alt+delete". Names are
// case-insensitive, except that a lone character is sent as written ("A" is
// a capital A). The modifiers are ctrl (also control), alt (also meta, opt,
// option) and shift. The keys are:
//
//   - enter (return), tab, esc (escape), backspace (bs), space
//   - up, down, left, right, home, end
//   - insert (ins), delete (del), pgup (pageup), pgdn (pagedown, pgdown)
//   - f1 through f12
//   - any single character, such as "a", "?", "é" or "日"; "+" is written
//     as "+" or, with modifiers, as "ctrl++"
//
// Keys are encoded the way xterm does without the kitty keyboard protocol or
// modifyOtherKeys: arrows, home and end send ESC O x in application cursor
// mode (DECCKM) and CSI x otherwise; with modifiers they send CSI 1;<mod> x,
// where mod is 1 + shift(1) + alt(2) + ctrl(4). Keys that have no modified
// form in that scheme (enter, tab, esc, backspace and characters) send ESC
// first for alt and drop modifiers they cannot express, except shift+tab
// (CSI Z), ctrl+backspace (BS) and the ctrl+character control codes.
//
// Application keypad mode (DECKPAM) changes only what the numeric keypad
// sends; this package does not expose keypad keys, so that mode is ignored.
package input

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pridkett/agentterm/vt"
)

const esc = "\x1b"

type mods struct{ shift, alt, ctrl bool }

// param is the xterm modifier parameter: 1 + shift + 2*alt + 4*ctrl.
func (m mods) param() int {
	p := 1
	if m.shift {
		p++
	}
	if m.alt {
		p += 2
	}
	if m.ctrl {
		p += 4
	}
	return p
}

func (m mods) any() bool { return m.shift || m.alt || m.ctrl }

var modNames = map[string]func(*mods){
	"ctrl":    func(m *mods) { m.ctrl = true },
	"control": func(m *mods) { m.ctrl = true },
	"alt":     func(m *mods) { m.alt = true },
	"meta":    func(m *mods) { m.alt = true },
	"opt":     func(m *mods) { m.alt = true },
	"option":  func(m *mods) { m.alt = true },
	"shift":   func(m *mods) { m.shift = true },
}

// aliases maps alternative key names to their canonical names.
var aliases = map[string]string{
	"return":   "enter",
	"escape":   "esc",
	"del":      "delete",
	"ins":      "insert",
	"pageup":   "pgup",
	"pagedown": "pgdn",
	"pgdown":   "pgdn",
	"bs":       "backspace",
}

// cursorKeys are the keys whose final byte follows ESC O or CSI.
var cursorKeys = map[string]byte{
	"up": 'A', "down": 'B', "right": 'C', "left": 'D', "home": 'H', "end": 'F',
}

// tildeKeys send CSI <n> ~.
var tildeKeys = map[string]int{
	"insert": 2, "delete": 3, "pgup": 5, "pgdn": 6,
	"f5": 15, "f6": 17, "f7": 18, "f8": 19, "f9": 20, "f10": 21, "f11": 23, "f12": 24,
}

// ss3Keys are F1-F4, which send ESC O P..S unmodified.
var ss3Keys = map[string]byte{"f1": 'P', "f2": 'Q', "f3": 'R', "f4": 'S'}

// otherKeys are the remaining named keys, handled in encodeNamed.
var otherKeys = []string{"enter", "tab", "esc", "backspace", "space"}

// KeyNames returns the canonical key names, then the modifiers and aliases,
// for use in tool descriptions. Any single character is also a valid key.
func KeyNames() []string {
	var keys []string
	keys = append(keys, otherKeys...)
	keys = append(keys, "up", "down", "left", "right", "home", "end", "insert", "delete", "pgup", "pgdn")
	for i := 1; i <= 12; i++ {
		keys = append(keys, "f"+strconv.Itoa(i))
	}
	return keys
}

// KeyHelp describes the key-name grammar in one paragraph, for tool
// descriptions.
const KeyHelp = `Key names are case-insensitive and may be prefixed with modifiers joined by "+": ctrl, alt (meta, opt), shift. ` +
	`Named keys: enter (return), tab, esc (escape), backspace (bs), space, up, down, left, right, home, end, ` +
	`insert (ins), delete (del), pgup (pageup), pgdn (pagedown), f1-f12. Any single character is also a key. ` +
	`Examples: "enter", "ctrl+c", "alt+x", "shift+tab", "ctrl+up", "f5", "a", "é".`

// Key encodes one named key, such as "enter", "ctrl+c", "alt+x",
// "shift+tab", "up", "f5", "pgdn", "a" or "é". See the package documentation
// for the grammar.
func Key(name string, m vt.Modes) ([]byte, error) {
	md, key, err := parseName(name)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(key) == 1 {
		r, _ := utf8.DecodeRuneInString(key)
		// A lone character keeps its case: "A" is a capital A.
		return encodeRune(r, md, name)
	}
	lk := strings.ToLower(key)
	if a, ok := aliases[lk]; ok {
		lk = a
	}
	if b, ok := encodeNamed(lk, md, m); ok {
		return b, nil
	}
	return nil, unknownKey(name, lk)
}

// Keys encodes a list of key names, in order.
func Keys(names []string, m vt.Modes) ([]byte, error) {
	var out []byte
	for i, n := range names {
		b, err := Key(n, m)
		if err != nil {
			return nil, fmt.Errorf("key %d: %w", i+1, err)
		}
		out = append(out, b...)
	}
	return out, nil
}

// parseName splits a key name into its modifiers and key. The key keeps its
// original case.
func parseName(name string) (mods, string, error) {
	var md mods
	if name == "" {
		return md, "", fmt.Errorf("empty key name")
	}
	rest := name
	for {
		i := strings.IndexByte(rest, '+')
		// A "+" at the end (or a lone "+") is the plus key itself.
		if i < 0 || i == len(rest)-1 {
			break
		}
		mod := strings.ToLower(strings.TrimSpace(rest[:i]))
		set, ok := modNames[mod]
		if !ok {
			return md, "", fmt.Errorf("key %q: unknown modifier %q (want ctrl, alt, meta, opt or shift)", name, rest[:i])
		}
		set(&md)
		rest = rest[i+1:]
	}
	if rest != " " {
		rest = strings.TrimSpace(rest)
	}
	if rest == "" {
		return md, "", fmt.Errorf("key %q: no key after modifiers", name)
	}
	return md, rest, nil
}

func encodeNamed(k string, md mods, m vt.Modes) ([]byte, bool) {
	altPrefix := func(s string) []byte {
		if md.alt {
			return []byte(esc + s)
		}
		return []byte(s)
	}
	if c, ok := cursorKeys[k]; ok {
		if md.any() {
			return fmt.Appendf(nil, "\x1b[1;%d%c", md.param(), c), true
		}
		if m.AppCursor {
			return []byte{0x1b, 'O', c}, true
		}
		return []byte{0x1b, '[', c}, true
	}
	if c, ok := ss3Keys[k]; ok {
		if md.any() {
			return fmt.Appendf(nil, "\x1b[1;%d%c", md.param(), c), true
		}
		return []byte{0x1b, 'O', c}, true
	}
	if n, ok := tildeKeys[k]; ok {
		if md.any() {
			return fmt.Appendf(nil, "\x1b[%d;%d~", n, md.param()), true
		}
		return fmt.Appendf(nil, "\x1b[%d~", n), true
	}
	switch k {
	case "enter":
		return altPrefix("\r"), true
	case "tab":
		if md.shift {
			return altPrefix(esc + "[Z"), true
		}
		return altPrefix("\t"), true
	case "esc":
		return altPrefix(esc), true
	case "backspace":
		if md.ctrl {
			return altPrefix("\x08"), true
		}
		return altPrefix("\x7f"), true
	case "space":
		if md.ctrl {
			return altPrefix("\x00"), true
		}
		return altPrefix(" "), true
	}
	return nil, false
}

// ctrlRune returns the control code ctrl+r sends, as xterm does.
func ctrlRune(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1, true
	}
	switch r {
	case '@', ' ', '2':
		return 0x00, true
	case '[', '3':
		return 0x1b, true
	case '\\', '4':
		return 0x1c, true
	case ']', '5':
		return 0x1d, true
	case '^', '6', '~':
		return 0x1e, true
	case '_', '7', '/':
		return 0x1f, true
	case '?', '8':
		return 0x7f, true
	}
	return 0, false
}

func encodeRune(r rune, md mods, name string) ([]byte, error) {
	if r == utf8.RuneError {
		return nil, fmt.Errorf("key %q: invalid UTF-8", name)
	}
	var b []byte
	switch {
	case md.ctrl:
		c, ok := ctrlRune(r)
		if !ok {
			return nil, fmt.Errorf("key %q: ctrl+%c has no control code (use a-z, @, [, \\, ], ^, _, ? or space)", name, r)
		}
		b = []byte{c}
	case md.shift:
		b = utf8.AppendRune(nil, unicode.ToUpper(r))
	default:
		b = utf8.AppendRune(nil, r)
	}
	if md.alt {
		b = append([]byte{0x1b}, b...)
	}
	return b, nil
}

func unknownKey(name, k string) error {
	all := slices.Concat(KeyNames(), slices.Collect(maps.Keys(aliases)))
	type cand struct {
		name string
		d    int
	}
	var cs []cand
	for _, n := range all {
		cs = append(cs, cand{n, levenshtein(k, n)})
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].d != cs[j].d {
			return cs[i].d < cs[j].d
		}
		return cs[i].name < cs[j].name
	})
	var near []string
	for _, c := range cs {
		if len(near) == 3 {
			break
		}
		if c.d <= max(2, len(k)/2) {
			near = append(near, c.name)
		}
	}
	msg := fmt.Sprintf("unknown key %q", name)
	if len(near) > 0 {
		msg += "; did you mean " + strings.Join(near, ", ") + "?"
	}
	return fmt.Errorf("%s (valid keys: %s, or any single character)", msg, strings.Join(KeyNames(), ", "))
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
