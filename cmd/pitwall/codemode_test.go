package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeModeHelp(t *testing.T) {
	var out bytes.Buffer
	if err := runCodeMode([]string{"--help"}, nil, &out); err != nil || !strings.Contains(out.String(), "--timeout") {
		t.Fatalf("err=%v stdout=%q", err, out.String())
	}
}

func TestCodeModeConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "servers.json")
	for _, tc := range []struct {
		args         []string
		config, want string
	}{
		{nil, "", "usage:"},
		{[]string{"--timeout", "bad"}, "", "invalid value"},
		{[]string{"--config", path, "--timeout", "0s"}, "", "usage:"},
		{[]string{"--config", path, "extra"}, "", "usage:"},
		{[]string{"--config", path}, "{", "unexpected end"},
		{[]string{"--config", path}, `{"mcpServers":{}}`, "expected mcpServers"},
		{[]string{"--config", path}, `{"mcpServers":{"math":{"args":[]}}}`, "name and command"},
	} {
		if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
			t.Fatal(err)
		}
		if err := runCodeMode(tc.args, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v %s: got %v, want %s", tc.args, tc.config, err, tc.want)
		}
	}
}
