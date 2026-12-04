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
		{[]string{"cast"}, "", "usage:"},
		{[]string{"cast", "--clear", "engineer=sol"}, "", "usage:"},
		{[]string{"cast", "not-a-pair"}, "", "use <agent>=<model>"},
		{[]string{"cast", "=sol"}, "", "use <agent>=<model>"},
		{[]string{"cast", "engineer="}, "", "use <agent>=<model>"},
	} {
		var stderr bytes.Buffer
		if code := runFleet(tc.args, strings.NewReader(tc.input), io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%q %q: %d %s, want %q", tc.args, tc.input, code, &stderr, tc.want)
		}
	}
}

func TestPrintFleetShowsCast(t *testing.T) {
	var out bytes.Buffer
	data := map[string]any{
		"owner": "w1",
		"plans": map[string]any{
			"w1": map[string]any{
				"Cast": map[string]string{"engineer": "neon", "designer": "opus"},
			},
		},
	}
	if err := printFleet(&out, data); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "Cast: designer=opus, engineer=neon") {
		t.Fatalf("printFleet missing Cast line:\n%s", got)
	}
}
