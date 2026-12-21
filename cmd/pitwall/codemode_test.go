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
	var out, stderr bytes.Buffer
	if err := runCodeMode([]string{"--help"}, nil, &out, &stderr); err != nil || out.Len() != 0 || !strings.Contains(stderr.String(), "-timeout") {
		t.Fatalf("err=%v stdout=%q stderr=%q", err, out.String(), stderr.String())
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
		if err := runCodeMode(tc.args, io.NopCloser(strings.NewReader("")), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v %s: got %v, want %s", tc.args, tc.config, err, tc.want)
		}
	}
}
