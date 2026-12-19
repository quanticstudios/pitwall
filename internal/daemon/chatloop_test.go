package daemon

import (
	"sync"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
)

// TestChatRenameArchiveReadOnLoop: rename and archive read the chat's tab
// on its loop, which owns c.cfg, so -race sees no read beside the loop's
// writes (l4 recheck6 Medium 3).
func TestChatRenameArchiveReadOnLoop(t *testing.T) {
	d, _ := chatDaemon(t, nil)
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir()})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	c, err := d.chat(r.Chat)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				// A write of the tab on the loop, as a move to a worktree makes.
				if !c.run(func() { ws := c.cfg.Workspace; c.cfg.Workspace = ws }) {
					return
				}
			}
		}
	}()
	for i := range 20 {
		if err := d.chatRename(proto.ChatRename{Chat: r.Chat, Title: "t" + string(rune('a'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	// The archive's read too runs beside the writer, which stops once the
	// chat's loop has ended.
	err = d.chatArchive(proto.ChatArchive{Chat: r.Chat})
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.chatRename(proto.ChatRename{Chat: r.Chat, Title: "gone"}); err == nil {
		t.Fatal("rename of an archived chat succeeded")
	}
}
