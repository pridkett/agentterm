package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunCommand(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"run", "--cols", "20", "--rows", "4", "--profile", "plain", "--", "/bin/sh", "-c", "printf 'hello'; read x; printf ' %s' \"$x\""},
		strings.NewReader("wait hello\nline there\nwait-exit\nscreen\n"), &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "hellothere\n there") {
		t.Fatalf("code %d out %q err %q", code, out.String(), errb.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "usage:"},
		{[]string{"bogus"}, "unknown command"},
		{[]string{"run"}, "name the program after --"},
		{[]string{"mcp", "--cell", "big", "--", "true"}, "--cell wants WxH"},
		{[]string{"run", "--profile", "sixel", "--", "true"}, "unknown profile"},
	} {
		var out, errb bytes.Buffer
		code := run(c.args, strings.NewReader(""), &out, &errb)
		if code == 0 || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%v: code %d stderr %q", c.args, code, errb.String())
		}
	}
	var out bytes.Buffer
	if run([]string{"keys"}, nil, &out, &out) != 0 || !strings.Contains(out.String(), "pgdn") {
		t.Fatalf("keys: %s", out.String())
	}
}
