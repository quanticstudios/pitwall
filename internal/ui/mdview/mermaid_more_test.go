package mdview

import (
	"image"
	"testing"
)

// TestMermaidHyphenIDs: a node ID may hold hyphens, and an arrow right
// after one still reads as an arrow.
func TestMermaidHyphenIDs(t *testing.T) {
	g, note := ParseMermaid("graph TD\napi-gw[API gateway]-->auth-svc\nauth-svc -.-> user-db\nA-->B")
	if g == nil {
		t.Fatal(note)
	}
	var ids []string
	for _, n := range g.Nodes {
		ids = append(ids, n.ID)
	}
	want := []string{"api-gw", "auth-svc", "user-db", "A", "B"}
	if len(ids) != len(want) {
		t.Fatalf("ids %q, want %q", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("ids %q, want %q", ids, want)
		}
	}
	if len(g.Edges) != 3 || !g.Edges[1].Dotted || g.Nodes[0].Label != "API gateway" {
		t.Errorf("edges %+v nodes %+v", g.Edges, g.Nodes)
	}
}

// TestMermaidSubgraph: a subgraph's nodes are its members, a nested one
// names its parent, and its title is the one written.
func TestMermaidSubgraph(t *testing.T) {
	g, note := ParseMermaid("flowchart TD\nsubgraph back [Back end]\n  api --> db\n  subgraph cache\n    redis\n  end\nend\nui --> api\napi --> redis")
	if g == nil {
		t.Fatal(note)
	}
	if len(g.Groups) != 2 {
		t.Fatalf("groups %+v", g.Groups)
	}
	b, c := g.Groups[0], g.Groups[1]
	name := func(is []int) (out []string) {
		for _, i := range is {
			out = append(out, g.Nodes[i].ID)
		}
		return out
	}
	if b.Label != "Back end" || len(b.Nodes) != 2 || b.Parent != -1 {
		t.Errorf("back: %+v %q", b, name(b.Nodes))
	}
	if c.Label != "cache" || len(c.Nodes) != 1 || name(c.Nodes)[0] != "redis" || c.Parent != 0 {
		t.Errorf("cache: %+v %q", c, name(c.Nodes))
	}
}

// TestMermaidSelfLoop: an edge from a node to itself loops out of its
// side and back, outside the box, and the chart makes room for it.
func TestMermaidSelfLoop(t *testing.T) {
	g, note := ParseMermaid("graph TD\nA --> A\nA --> B")
	if g == nil {
		t.Fatal(note)
	}
	pl := g.Layout([]image.Point{{60, 30}, {60, 30}}, 20, 40)
	l := pl.Lines[0]
	if len(l) < 4 {
		t.Fatalf("self loop %v", l)
	}
	a := pl.Nodes[0]
	out := false
	for _, p := range l {
		if !p.In(a.Inset(-1)) {
			out = true
		}
		if !p.In(image.Rectangle{Max: pl.Size}.Inset(-1)) {
			t.Errorf("point %v outside %v", p, pl.Size)
		}
	}
	if !out {
		t.Errorf("self loop %v stays inside its node %v", l, a)
	}
	if l[0] == l[len(l)-1] {
		t.Errorf("self loop starts where it ends: %v", l)
	}
}
