package daemon

import (
	"strings"
	"sync"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// TestFSNoBirthTime: a trusted repo whose file system stops reporting
// birth times (a fake stat source) answers unsupported to every fs
// command, with the reason.
func TestFSNoBirthTime(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	d, gui, c, _ := filesDaemon(t, &profiles, &mu)
	repo := realRepo(t)
	localTab(t, gui, d, repo)
	chat := startIn(t, c, map[string]any{"dir": repo})
	if r := fsCall(c, "fsListDir", chat, "."); r["ok"] != true {
		t.Fatalf("fsListDir with birth times: %v", r)
	}
	t.Cleanup(pinned.WithoutBirthTimes())
	for _, typ := range []string{"fsListDir", "fsReadFile", "fsSearchContent", "fsWriteFile"} {
		r := fsCall(c, typ, chat, "x.txt", "query", "x", "text", "x")
		if r["code"] != "unsupported" || !strings.Contains(r["message"].(string), "birth time") {
			t.Errorf("%s without birth times: %v, want unsupported", typ, r)
		}
	}
}
