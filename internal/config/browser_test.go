package config

import "testing"

func TestBrowserCaptureDefault(t *testing.T) {
	for text, want := range map[string]bool{"": true, "[browser]\npersistent_profile=false": false} {
		s, probs := LoadFile(write(t, t.TempDir(), "config.toml", text))
		if len(probs) != 0 || s.BrowserPersistentProfile != want {
			t.Fatal(text, probs)
		}
	}
}
