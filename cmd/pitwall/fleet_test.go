package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestFleetCLIRejectsBadInput(t *testing.T) {
	for _, tc := range []struct {
		args        []string
		input, want string
	}{
		{[]string{"set"}, `[{"ticket":]`, "fleet map"},
		{[]string{"set"}, `[{}]`, "ticket is required"},
		{[]string{"set"}, `[{"ticket":"DEMO-1"},{"ticket":"DEMO-1"}]`, "twice"},
		{[]string{"set"}, `{"ticket":"DEMO-1","waits_for":[{}]}`, "invalid waits_for"},
		{[]string{"set"}, `{"ticket":"DEMO-1"} {}`, "fleet map"},
		{[]string{"ls", "extra"}, "", "usage:"},
		{[]string{"choose"}, "", "usage:"},
		{[]string{"clear", "--json"}, "", "flag provided"},
	} {
		var stderr bytes.Buffer
		if code := runFleet(tc.args, strings.NewReader(tc.input), io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%q %q: %d %s, want %q", tc.args, tc.input, code, &stderr, tc.want)
		}
	}
}
