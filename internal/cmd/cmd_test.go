package cmd

import (
	"io"
	"strings"
	"testing"
)

func TestUsageErrorsExit2(t *testing.T) {
	cases := map[string][]string{
		"unknown command": {"nope"},
		"extra argument":  {"whoami", "extra"},
		"unknown flag":    {"info", "--nope"},
	}
	for name, args := range cases {
		var errOut strings.Builder
		if code := run(args, io.Discard, &errOut); code != 2 {
			t.Errorf("%s: exit %d (%s), want 2", name, code, errOut.String())
		}
	}
	var errOut strings.Builder
	run([]string{"nope"}, io.Discard, &errOut)
	if !strings.Contains(errOut.String(), "Unknown command: nope. See hatchbox help") {
		t.Errorf("message: %q", errOut.String())
	}
}

func TestNoCommandShowsHelp(t *testing.T) {
	var out strings.Builder
	if code := run(nil, &out, io.Discard); code != 0 || !strings.Contains(out.String(), "hatchbox login") && !strings.Contains(out.String(), "login") {
		t.Errorf("exit %d, output %q", code, out.String())
	}
}
