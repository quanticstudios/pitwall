package phone

import (
	"github.com/quanticstudios/pitwall/internal/flow"
	"testing"
)

func TestImagePending(t *testing.T) {
	for _, text := range []string{"Describe the colors.", ""} {
		c := Chat{}
		p := c.Send(text)
		p.Image = true
		c.Add([]flow.Entry{{Seq: 1, Kind: flow.EntryUser, Text: text + "[Image #1]"}})
		if c.Has(p) {
			t.Fatal("image message stayed pending")
		}
	}
	c := Chat{}
	p := c.Send("hello")
	c.Add([]flow.Entry{{Seq: 1, Kind: flow.EntryUser, Text: "hello[Image #1]"}})
	if !c.Has(p) {
		t.Fatal("settled a text message against a different prompt")
	}
}

func TestSkillRewritePending(t *testing.T) {
	c := Chat{}
	p := c.Send("fix everything using /fleet")
	c.Add([]flow.Entry{{Seq: 1, Kind: flow.EntryUser, Text: "/fleet fix everything using /fleet"}})
	if c.Has(p) {
		t.Fatal("rewritten mid-text skill message stayed pending")
	}
	c2 := Chat{}
	p2 := c2.Send("fix everything using /fleet")
	c2.Add([]flow.Entry{{Seq: 1, Kind: flow.EntryUser, Text: "other fix everything using /fleet"}})
	if !c2.Has(p2) {
		t.Fatal("settled against a non-skill prefix")
	}
}
