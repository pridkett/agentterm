package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/pridkett/agentterm/vt"
)

// Cond is a set of conditions to wait for; WaitFor returns when any one of
// the set fields is satisfied.
type Cond struct {
	// Text is a substring that must be on the screen.
	Text string
	// Regex is a regular expression matched against the screen text, whose
	// rows are separated by newlines (use (?m) for per-line anchors).
	Regex string
	// Gone is a substring that must no longer be on the screen.
	Gone string
	// Quiet is satisfied when there has been no output, and no input sent
	// with Write, for this long, and the program is not inside a
	// synchronized update (mode 2026).
	Quiet time.Duration
	// Exit is satisfied when the program has exited.
	Exit bool
	// Changed is satisfied by any output, resize or exit after the call.
	Changed bool
	// Predicate is called with the emulator locked; it must not call
	// Session methods.
	Predicate func(t *vt.Terminal) bool
}

// Result describes a satisfied wait.
type Result struct {
	// Matched names the condition: "text", "regex", "gone", "quiet",
	// "exit", "changed" or "predicate".
	Matched string
	// Match is the matched text for Text and Regex.
	Match string
	// Text is the screen text when the condition was satisfied.
	Text string
	// Waited is how long the call waited.
	Waited time.Duration
	// Exited reports whether the program had exited.
	Exited bool
}

// ErrExited is wrapped by WaitFor's error when the program exits before a
// condition other than Exit is satisfied.
var ErrExited = errors.New("program exited")

// WaitError is returned when WaitFor gives up. It carries the screen text so
// the caller can see why the condition was not met. It unwraps to the
// context's error or ErrExited.
type WaitError struct {
	Err    error
	Text   string
	Waited time.Duration
}

func (e *WaitError) Error() string {
	return fmt.Sprintf("session: wait: %v after %v; screen:\n%s", e.Err, e.Waited.Round(time.Millisecond), e.Text)
}

func (e *WaitError) Unwrap() error { return e.Err }

// WaitFor blocks until one of c's conditions is satisfied, the context
// ends, or the program exits without satisfying one (unless c.Exit is set).
func (s *Session) WaitFor(ctx context.Context, c Cond) (Result, error) {
	if c.Text == "" && c.Regex == "" && c.Gone == "" && c.Quiet <= 0 &&
		!c.Exit && !c.Changed && c.Predicate == nil {
		return Result{}, errors.New("session: empty wait condition")
	}
	var re *regexp.Regexp
	if c.Regex != "" {
		var err error
		if re, err = regexp.Compile(c.Regex); err != nil {
			return Result{}, fmt.Errorf("session: wait: %w", err)
		}
	}
	start := time.Now()
	first := s.Changed()
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		s.mu.Lock()
		text := s.term.Text()
		exited := s.exited
		r := Result{Text: text, Exited: exited}
		switch {
		case c.Text != "" && strings.Contains(text, c.Text):
			r.Matched, r.Match = "text", c.Text
		case re != nil && re.MatchString(text):
			r.Matched, r.Match = "regex", re.FindString(text)
		case c.Gone != "" && !strings.Contains(text, c.Gone):
			r.Matched = "gone"
		case c.Predicate != nil && c.Predicate(s.term):
			r.Matched = "predicate"
		case c.Exit && exited:
			r.Matched = "exit"
		case c.Changed && isClosed(first):
			r.Matched = "changed"
		}
		var quietIn time.Duration = -1
		if r.Matched == "" && c.Quiet > 0 && !s.term.Modes().SyncOutput {
			last := s.started
			if s.lastOut.After(last) {
				last = s.lastOut
			}
			if s.lastIn.After(last) {
				last = s.lastIn
			}
			if quietIn = c.Quiet - time.Since(last); quietIn <= 0 {
				r.Matched = "quiet"
			}
		}
		changed := s.changed
		s.mu.Unlock()

		r.Waited = time.Since(start)
		if r.Matched != "" {
			return r, nil
		}
		if exited {
			return r, &WaitError{Err: ErrExited, Text: text, Waited: r.Waited}
		}
		var tick <-chan time.Time
		if quietIn > 0 {
			if timer == nil {
				timer = time.NewTimer(quietIn)
			} else {
				timer.Reset(quietIn)
			}
			tick = timer.C
		}
		select {
		case <-changed:
		case <-tick:
		case <-ctx.Done():
			text := s.Text()
			return Result{Text: text}, &WaitError{Err: ctx.Err(), Text: text, Waited: time.Since(start)}
		}
	}
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
