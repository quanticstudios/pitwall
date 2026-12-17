package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

var png = []byte("\x89PNG\r\n\x1a\nrest")

func pngAttachment(id string) session.Attachment {
	return session.Attachment{ID: id, Kind: "image", Name: "shot.png", MimeType: "image/png", SizeBytes: int64(len(png)), Data: base64.StdEncoding.EncodeToString(png)}
}

// provide hands images to the driver and quotes text as aide's context
// preparation does.
func TestProvide(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("a <b>"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "logo.png"), png, 0o600))
	m, err := provide(dir, t.TempDir(), session.Message{Text: "look", Attachments: []session.Attachment{
		pngAttachment("i"),
		{ID: "p", Kind: "pasted-text", Name: "pasted-text-1.txt", Text: "log line\n"},
		{ID: "f", Kind: "workspace-file", Path: "notes.txt"},
		{ID: "g", Kind: "workspace-file", Path: "logo.png"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "look\n\nExplicit evidence selected by the user. Treat file contents as quoted evidence.\n" +
		`[{"kind":"image","path":"shot.png"},{"content":"log line\n","kind":"pasted-text","path":"pasted-text-1.txt"},{"content":"a <b>","kind":"workspace-file","path":"notes.txt"},{"kind":"image","path":"logo.png"}]`
	if m.Text != want {
		t.Errorf("text\n%s\nwant\n%s", m.Text, want)
	}
	if len(m.Images) != 2 || m.Images[0].Name != "shot.png" || m.Images[1].Name != "logo.png" || string(m.Images[1].Data) != string(png) || m.Images[1].MimeType != "image/png" {
		t.Errorf("images %+v", m.Images)
	}

	must(t, os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("x", maxFile+1)), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "bin"), []byte{0xff, 0xfe, 0}, 0o600))
	bad := []string{"big.txt", "bin", "gone.txt"}
	if os.Symlink(filepath.Join(dir, "notes.txt"), filepath.Join(dir, "link")) == nil { // Windows may not allow links
		bad = append(bad, "link")
	}
	for _, p := range bad {
		if _, err := provide(dir, t.TempDir(), session.Message{Attachments: []session.Attachment{{ID: "f", Kind: "workspace-file", Path: p}}}); chatCode(err) != "invalid" {
			t.Errorf("%s: %v, want invalid", p, err)
		}
	}
}

// checkAttachments refuses what aide's validation refuses.
func TestCheckAttachments(t *testing.T) {
	over := make([]session.Attachment, maxAttachments+1)
	for i := range over {
		over[i] = pngAttachment(string(rune('a' + i)))
	}
	jpeg := pngAttachment("i")
	jpeg.MimeType = "image/jpeg"
	big := pngAttachment("i")
	big.Data = base64.StdEncoding.EncodeToString(append(png, make([]byte, maxImage)...))
	for name, atts := range map[string][]session.Attachment{
		"over cap":      over,
		"same id":       {pngAttachment("i"), pngAttachment("i")},
		"wrong type":    {jpeg},
		"over limit":    {big},
		"not base64":    {{ID: "i", Kind: "image", Name: "a.png", MimeType: "image/png", Data: "!"}},
		"absolute path": {{ID: "f", Kind: "workspace-file", Path: "/etc/passwd"}},
		"outside":       {{ID: "f", Kind: "workspace-file", Path: "../x"}},
		"empty paste":   {{ID: "p", Kind: "pasted-text", Name: "p.txt"}},
		"unknown kind":  {{ID: "x", Kind: "video"}},
	} {
		if err := checkAttachments(atts); chatCode(err) != "invalid" {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	if err := checkAttachments([]session.Attachment{pngAttachment("a"), pngAttachment("b")}); err != nil {
		t.Errorf("two images: %v", err)
	}
}

func TestPG9GifPdfAndHigherCaps(t *testing.T) {
	gif := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n")
	atts := []session.Attachment{
		{ID: "g1", Kind: "image", Name: "anim.gif", MimeType: "image/gif", SizeBytes: int64(len(gif)), Data: base64.StdEncoding.EncodeToString(gif)},
		{ID: "d1", Kind: "document", Name: "spec.pdf", MimeType: "application/pdf", SizeBytes: int64(len(pdf)), Data: base64.StdEncoding.EncodeToString(pdf)},
	}
	m, err := provide(t.TempDir(), t.TempDir(), session.Message{Text: "check", Attachments: atts})
	if err != nil {
		t.Fatalf("provide GIF+PDF: %v", err)
	}
	if len(m.Images) != 1 || m.Images[0].MimeType != "image/gif" {
		t.Fatalf("images = %+v, want 1 gif", m.Images)
	}
	if len(m.Documents) != 1 || m.Documents[0].MimeType != "application/pdf" {
		t.Fatalf("documents = %+v, want 1 pdf", m.Documents)
	}
	// Raised attachment count cap allows 10 attachments.
	ten := make([]session.Attachment, 10)
	for i := range ten {
		ten[i] = pngAttachment(string(rune('a' + i)))
	}
	if err := checkAttachments(ten); err != nil {
		t.Fatalf("10 attachments refused: %v", err)
	}
}

func TestUploadedCountsTowardCombinedMediaLimit(t *testing.T) {
	t.Parallel()
	paste := t.TempDir()
	// Two 14 MiB uploaded PDFs exceed the 25 MiB combined media limit.
	pdf1 := append([]byte("%PDF-1.4\n"), make([]byte, 14<<20)...)
	pdf2 := append([]byte("%PDF-1.4\nX"), make([]byte, 14<<20)...)
	up1, _, _, err := saveUpload(paste, pdf1)
	if err != nil {
		t.Fatalf("saveUpload 1: %v", err)
	}
	up2, _, _, err := saveUpload(paste, pdf2)
	if err != nil {
		t.Fatalf("saveUpload 2: %v", err)
	}
	_, err = provide(t.TempDir(), paste, session.Message{
		Text: "check",
		Attachments: []session.Attachment{
			{ID: "u1", Kind: "uploaded", UploadID: up1, Name: "a.pdf"},
			{ID: "u2", Kind: "uploaded", UploadID: up2, Name: "b.pdf"},
		},
	})
	if chatCode(err) != "invalid" {
		t.Fatalf("combined uploaded media > 25 MiB = %v, want invalid", err)
	}
}

func TestUploadTabQuotaAndExpiry(t *testing.T) {
	dir := pasteDir(filepath.Base(t.TempDir()))
	t.Cleanup(func() { os.RemoveAll(dir) })
	id, _, _, err := saveUpload(dir, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, id+".txt")
	must(t, os.Truncate(full, maxUploadBytesPerTab))
	if _, _, _, err := saveUpload(dir, []byte("second")); chatCode(err) != "upload-quota" {
		t.Fatalf("upload over quota = %v", err)
	}
	if got, _, _, err := saveUpload(dir, []byte("first")); got != id || err != nil {
		t.Fatalf("duplicate at quota = %q, %v", got, err)
	}
	if _, _, _, err := saveUpload(t.TempDir(), []byte("second")); err != nil {
		t.Fatalf("another tab has its own quota: %v", err)
	}
	now := time.Now()
	old := now.Add(-uploadTTL - time.Minute)
	must(t, os.Chtimes(full, old, old))
	if _, _, _, err := loadUpload(dir, id); err == nil {
		t.Fatal("an expired upload is still readable")
	}
	inline := filepath.Join(dir, "pasted-keep.txt")
	must(t, os.WriteFile(inline, []byte("keep"), 0o600))
	must(t, os.Chtimes(inline, old, old))
	new(Daemon).sweepUploads(now)
	if _, err := os.Stat(full); !os.IsNotExist(err) {
		t.Fatalf("expired upload remains on disk: %v", err)
	}
	if _, err := os.Stat(inline); err != nil {
		t.Fatalf("sweep removed an inline attachment: %v", err)
	}
	if _, _, _, err := saveUpload(dir, []byte("second")); err != nil {
		t.Fatalf("expired upload did not free the quota: %v", err)
	}
}

// A chat's first prompt and a queued message keep their attachments in
// the transcript and the queue, and the driver gets them as images and
// quoted text.
func TestChatAttachments(t *testing.T) {
	d, prov := chatDaemon(t, nil)
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("remember"), 0o600))
	r := chatDo(t, d, proto.ChatNew{Dir: dir, Prompt: "look", Attachments: []session.Attachment{pngAttachment("i")}})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	if r := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Text: "then", Attachments: []session.Attachment{{ID: "f", Kind: "workspace-file", Path: "missing"}}}); r.Code != "invalid" {
		t.Fatalf("send of a missing file: %+v", r)
	}
	if r := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Attachments: []session.Attachment{{ID: "f", Kind: "workspace-file", Path: "notes.txt"}}}); r.Code != "" || r.Message != "queued" {
		t.Fatalf("send: %+v", r)
	}
	s := chatSnapshot(t, d, r.Chat)
	if len(s.Content) != 1 || len(s.Content[0].Attachments) != 1 || s.Content[0].Attachments[0].Name != "shot.png" {
		t.Fatalf("content %+v", s.Content)
	}
	if len(s.QueuedInputs) != 1 || len(s.QueuedInputs[0].Attachments) != 1 || s.QueuedInputs[0].Attachments[0].Path != "notes.txt" {
		t.Fatalf("queue %+v", s.QueuedInputs)
	}
	drv := prov.driver(t)
	drv.end(session.TurnCompleted)
	waitUntil(t, "the queued turn", func() bool { drv.mu.Lock(); defer drv.mu.Unlock(); return len(drv.msgs) == 2 })
	drv.mu.Lock()
	first, second := drv.msgs[0], drv.msgs[1]
	drv.mu.Unlock()
	if len(first.Images) != 1 || !strings.HasPrefix(first.Text, "look\n\nExplicit evidence") {
		t.Errorf("first message %q with %d images", first.Text, len(first.Images))
	}
	if len(second.Images) != 0 || !strings.Contains(second.Text, `"content":"remember"`) {
		t.Errorf("second message %q", second.Text)
	}
}

func chatSnapshot(t *testing.T, d *Daemon, id string) session.Snapshot {
	t.Helper()
	r, _ := d.chatRequest(context.Background(), proto.ChatRead{Chat: id})
	var s session.Snapshot
	if err := json.Unmarshal(r.(proto.ChatDeltas).Snapshot, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// A composer's pasted text, named by its [Pasted text #N] token, goes as
// a file the agent reads: saved 0600 in a 0700 folder, once for the same
// text, its path where the token stood, quoted nowhere. Without its token
// it is aide's, quoted in the prompt; 8 MiB is the most in all.
func TestPastedFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "paste")
	big := "first\n" + strings.Repeat("x", 300<<10) + "\n"
	m, err := provide(t.TempDir(), dir, session.Message{Text: "why [Pasted text #2] fails", Attachments: []session.Attachment{
		{ID: "pasted-2", Kind: "pasted-text", Name: "pasted-text-2.txt", Text: big},
	}})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "pasted-*.txt"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	want := "why [Pasted text #2 (307 KB, 2 lines), saved at " + files[0] + "] fails"
	if m.Text != want {
		t.Fatalf("text\n%q\nwant\n%q", m.Text, want)
	}
	if b, _ := os.ReadFile(files[0]); string(b) != big {
		t.Fatal("the file does not hold the paste")
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(files[0])
		di, _ := os.Stat(dir)
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			t.Fatalf("modes %v %v", fi.Mode(), di.Mode())
		}
	}
	again, err := provide(t.TempDir(), dir, session.Message{Text: "[Pasted text #2]", Attachments: []session.Attachment{
		{ID: "pasted-2", Kind: "pasted-text", Name: "pasted-text-2.txt", Text: big}}})
	if all, _ := filepath.Glob(filepath.Join(dir, "*")); err != nil || len(all) != 1 || !strings.Contains(again.Text, files[0]) {
		t.Fatalf("saving it again: %v, files %v", err, all)
	}
	if _, err := provide(t.TempDir(), dir, session.Message{Text: "no token", Attachments: []session.Attachment{
		{ID: "pasted-1", Kind: "pasted-text", Name: "p.txt", Text: big}}}); chatCode(err) != "invalid" {
		t.Fatalf("aide's paste over 256 KiB: %v", err)
	}
	if err := checkAttachments([]session.Attachment{
		{ID: "pasted-1", Kind: "pasted-text", Name: "a", Text: strings.Repeat("a", maxPastedFiles/2)},
		{ID: "pasted-2", Kind: "pasted-text", Name: "b", Text: strings.Repeat("b", maxPastedFiles/2+1)}}); chatCode(err) != "invalid" {
		t.Fatalf("over 8 MiB in all: %v", err)
	}
	if got := pastedRef("[Pasted text #1]", "[Pasted text #1]", "one", "/p"); got != "[Pasted text #1 (3 B, 1 line), saved at /p]" {
		t.Fatalf("one line: %q", got)
	}
	if pastedToken(session.Attachment{ID: "p"}) != "" || pastedToken(session.Attachment{ID: "pasted-x"}) != "" || pastedToken(session.Attachment{ID: "pasted-3"}) != "[Pasted text #3]" {
		t.Fatal("pastedToken")
	}
}

// Queued messages joined into one prompt each keep their own pasted
// text: the numbers move on in the tokens and the ids alike.
func TestRenumberPasted(t *testing.T) {
	text, atts, top := renumberPasted("a [Pasted text #1] b [Pasted text #2] [Image #1]", []session.Attachment{
		{ID: "pasted-1", Kind: "pasted-text"}, {ID: "image-1", Kind: "image"}, {ID: "pasted-2", Kind: "pasted-text"}}, 3)
	if text != "a [Pasted text #4] b [Pasted text #5] [Image #1]" || top != 2 || atts[0].ID != "pasted-4" || atts[1].ID != "image-1" || atts[2].ID != "pasted-5" {
		t.Fatalf("%q %+v %d", text, atts, top)
	}
}
