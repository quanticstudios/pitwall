package fleet

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/model"
)

// boxes are every text box Layout placed, named for failure messages.
func boxes(d Diagram) (names []string, rs []Rect) {
	for _, h := range d.Headers {
		names, rs = append(names, "header "+h.Text), append(rs, h.Box)
	}
	for _, l := range d.Lanes {
		names, rs = append(names, "label "+l.Lane.ID), append(rs, l.Label.Box)
		if l.Lane.Queued {
			names, rs = append(names, "wait "+l.Lane.ID), append(rs, l.Wait)
		}
	}
	for _, r := range d.Rings {
		if !r.Ring.Planned() {
			names, rs = append(names, "ring label "+r.Ring.Branch), append(rs, r.Label)
		}
	}
	return names, rs
}

func TestLayoutManyWorkersNoOverlap(t *testing.T) {
	for _, n := range []int{1, 9, 24, 50} {
		g := many(n).build()
		if len(g.Lanes()) != n+1 {
			t.Fatalf("%d workers: %d lanes", n, len(g.Lanes()))
		}
		for _, w := range []float32{0, 1280, 1920} {
			d := Layout(g, Options{Width: w, Messages: w > 1500})
			if len(d.Lanes) != n+1 {
				t.Fatalf("%d lanes laid out, want %d", len(d.Lanes), n+1)
			}
			names, rs := boxes(d)
			for i := range rs {
				for j := i + 1; j < len(rs); j++ {
					if rs[i].Overlaps(rs[j]) {
						t.Errorf("n=%d w=%v: %s %v overlaps %s %v", n, w, names[i], rs[i], names[j], rs[j])
					}
				}
			}
			// No line or ring crosses a lane's label.
			for _, l := range d.Lanes {
				var paths [][]Point
				for _, o := range d.Lanes {
					paths = append(paths, o.Path)
				}
				var obs []Rect
				for _, r := range d.Rings {
					paths = append(paths, r.Tail)
					obs = append(obs, Rect{Point{r.At.X - ringR, r.At.Y - ringR}, Point{r.At.X + ringR, r.At.Y + ringR}})
				}
				if right := freeRight(l.Label.Box, paths, obs); l.Label.Box.Max.X > right+labelGap {
					t.Errorf("n=%d: %s label reaches %v, a line or ring starts at %v", n, l.Lane.ID, l.Label.Box.Max.X, right+labelGap)
				}
				if l.Label.Ticket == "" {
					t.Errorf("%s lost its ticket", l.Lane.ID)
				}
			}
			for i := 1; i < len(d.Lanes); i++ {
				if gap := d.Lanes[i].Y - d.Lanes[i-1].Y; gap < Pitch {
					t.Errorf("%s is %v below the lane above", d.Lanes[i].Lane.ID, gap)
				}
			}
		}
	}
}

func TestLongLabelShortens(t *testing.T) {
	f := many(10)
	p := f.st.Fleet["o"]
	p.Tasks = append(p.Tasks, model.FleetTask{ID: "title-only", Title: "A queued title with no ticket or branch", Driver: "normal"})
	f.st.Fleet["o"] = p
	d := Layout(f.build(), Options{Width: 840})
	var cut int
	for _, l := range d.Lanes {
		if l.Lane.Task == "title-only" {
			label := l.Label
			want := float32(iconW + 7*len(label.Title)) // no ticket, so no column
			if label.TitleX != label.Box.Min.X+iconW {
				t.Errorf("title-only label starts at %v, want right after its icon at %v", label.TitleX, label.Box.Min.X+iconW)
			}
			if label.Title == "" || label.Ticket != "" || label.Box.Max.X-label.Box.Min.X < want {
				t.Errorf("title-only label %+v, want width at least %v", label, want)
			}
		}
		if strings.HasSuffix(l.Label.Title, "…") {
			cut++
		}
		if l.Label.Box.Max.X > d.StageX(StagePR)-ringR {
			t.Errorf("%s label ends at %v, past the PR ring", l.Lane.ID, l.Label.Box.Max.X)
		}
	}
	if cut == 0 {
		t.Error("no long title was shortened")
	}
}

func TestLayoutGeometry(t *testing.T) {
	g := many(9).build()
	d := Layout(g, Options{})
	// Working sits workingMin past Claimed on a narrow map; the rest share
	// what is left in the mock's proportions.
	span := float32(MinWidth - leftPad - rightPad)
	wantPR := 30 + workingMin + (stationFrac[StagePushed]+stationFrac[StagePR])*span*(span-workingMin)/(span*(1-stationFrac[StageWorking]))
	if d.Width != MinWidth || d.StageX(StageClaimed) != 30 || d.StageX(StageWorking) != 30+workingMin || abs(d.StageX(StagePR)-wantPR) > 0.01 || abs(d.StageX(StageMerged)-(MinWidth-rightPad)) > 0.01 {
		t.Errorf("width %v stations %v %v %v, want the %v map", d.Width, d.StageX(StageClaimed), d.StageX(StagePR), d.StageX(StageMerged), MinWidth)
	}
	m := Layout(g, Options{Messages: true})
	if m.StageX(StageClaimed) != NodeColumn+30 || len(m.Nodes) != 3 || len(d.Nodes) != 0 {
		t.Errorf("messages: claimed at %v, nodes %d / %d", m.StageX(StageClaimed), len(m.Nodes), len(d.Nodes))
	}
	if w := Layout(g, Options{Width: 1680}); abs(w.StageX(StageMerged)-(1680-rightPad)) > 0.01 {
		t.Errorf("wide: rail at %v", w.StageX(StageMerged))
	} else if wp := (w.StageX(StagePushed) - w.StageX(StageWorking)) / (w.StageX(StageMerged) - w.StageX(StageClaimed)); abs(wp-0.41) > 0.001 {
		t.Errorf("wide: Working to Pushed takes %v of the map, want 0.41", wp)
	}
	// The group ring sits on its middle member's row; only bottom rings
	// have a tail into the rail, stacked ones a bar.
	var tails, bars int
	for _, r := range d.Rings {
		if len(r.Tail) > 0 {
			tails++
		}
		if r.HasBar {
			bars++
			if r.Bar[0].Y >= r.Bar[1].Y {
				t.Errorf("bar %v points down", r.Bar)
			}
		}
		if r.Ring.Group && r.At.Y != d.Lanes[2].Y {
			t.Errorf("group ring at %v, want the third of five members at %v", r.At.Y, d.Lanes[2].Y)
		}
	}
	if tails != 1 || bars != 3 {
		t.Errorf("%d tails, %d bars; want the group PR's tail and the w06, w07, queued bars", tails, bars)
	}
	if !reflect.DeepEqual(d, Layout(g, Options{})) {
		t.Error("the same graph laid out twice differs")
	}
}

func TestLayoutDrawsGroupWithoutDirectMembers(t *testing.T) {
	f := queuedFx()
	p := f.st.Fleet["o"]
	p.Tasks = p.Tasks[:2]
	p.Tasks[0].Stack = "tables"
	p.Tasks[1].Stack = ""
	f.st.Fleet["o"] = p
	f.pr("w4", 653, "fleet/tables", model.CheckNone)
	d := Layout(f.build(), Options{})
	if len(d.Rings) != 3 {
		t.Fatalf("rings %+v, want group, worker and queued rings", d.Rings)
	}
	group := d.Rings[0]
	if !group.Ring.Group || len(group.Tail) < 2 || group.Tail[len(group.Tail)-1].X != d.Rails[0].X {
		t.Fatalf("group ring %+v, want a path to its rail", group)
	}
	for _, child := range d.Rings[1:] {
		if child.Ring.Under != group.Ring || !child.HasBar || child.Bar[0].Y != group.At.Y+ringR ||
			child.Bar[1].Y <= child.Bar[0].Y || len(child.Tail) != 0 {
			t.Errorf("child ring %+v, want a bar to the group and no rail tail", child)
		}
	}
	if part := Layout(f.build(), Options{Top: group.At.Y - joinRise - 2, Bottom: group.At.Y - joinRise + 2}); len(part.Rings) != 1 || !part.Rings[0].Ring.Group {
		t.Errorf("rings visible at the group tail %+v", part.Rings)
	}
}

func TestDiagonalJoinsScrollAndHit(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("a", "o", "/r", "a")
	f.tab("b", "o", "/r", "b")
	g := f.build()
	all := Layout(g, Options{})
	for _, lane := range all.Lanes {
		end := lane.Path[len(lane.Path)-1]
		top, bottom := end.Y-2, end.Y+2
		for _, d := range []Diagram{all, Layout(g, Options{Top: top, Bottom: bottom})} {
			h := d.Hit(end)
			if h.Kind != HitLane || h.Lane != lane.Lane {
				t.Errorf("join for %s at %+v hit %+v", lane.Lane.ID, end, h)
			}
		}
	}
}

func TestMessageActorsFitDiagram(t *testing.T) {
	f := many(1)
	plan := f.st.Fleet["o"]
	plan.Tasks = plan.Tasks[:1]
	f.st.Fleet["o"] = plan
	for _, g := range []Graph{{}, f.build()} {
		d := Layout(g, Options{Messages: true})
		last := d.Nodes[len(d.Nodes)-1]
		if last.ID != NodePitwall || last.Box.Max.Y > d.Height {
			t.Errorf("last node %+v exceeds diagram height %v", last, d.Height)
		}
		if part := Layout(g, Options{Messages: true, Top: last.Box.Min.Y, Bottom: d.Height}); len(part.Nodes) != 1 || part.Nodes[0] != last {
			t.Errorf("viewport at the bottom of the diagram has nodes %+v", part.Nodes)
		}
	}
}

func TestTwoReposTwoRails(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/one", "main")
	f.tab("w1", "o", "/one", "x")
	f.tab("w2", "o", "/two", "y")
	d := Layout(f.build(), Options{})
	if len(d.Rails) != 2 || d.Rails[0].Y1 >= d.Rails[1].Y0 || d.Rails[1].Base != UnknownBase {
		t.Errorf("rails %+v", d.Rails)
	}
}

func TestHit(t *testing.T) {
	d := Layout(stack3().build(), Options{Messages: true})
	a, b := d.Lanes[0], d.Lanes[1]
	// A lane's block runs from above its title row to just under its line.
	if h := d.Hit(Point{d.StageX(StageWorking), a.Y + 9}); h.Kind != HitLane || h.Lane != a.Lane {
		t.Errorf("under a's line: %+v", h)
	}
	if h := d.Hit(Point{d.StageX(StageWorking), b.Y - 20}); h.Kind != HitLane || h.Lane != b.Lane {
		t.Errorf("b's title row: %+v", h)
	}
	if h := d.Hit(Point{d.StageX(StageWorking), a.Y + 14}); h.Kind != HitNone {
		t.Errorf("the gap between a and b: %+v", h)
	}
	if h := d.Hit(Point{d.StageX(StagePR) + 5, b.Y}); h.Kind != HitRing || h.Ring != b.Lane.Ring {
		t.Errorf("b's ring: %+v", h)
	}
	if h := d.Hit(d.Nodes[1].At); h.Kind != HitNode || h.Node != NodeYou {
		t.Errorf("you node: %+v", h)
	}
	if h := d.Hit(Point{d.Width - 5, 5}); h.Kind != HitNone {
		t.Errorf("empty corner: %+v", h)
	}
	if p, ok := d.Anchor("a"); !ok || p.Y != a.Y || p.X != d.StageX(StageCI) {
		t.Errorf("anchor a %v %v", p, ok)
	}
}

func TestVirtualRows(t *testing.T) {
	g := many(50).build()
	all := Layout(g, Options{})
	top, bottom := all.Lanes[20].Y-10, all.Lanes[30].Y+10
	part := Layout(g, Options{Top: top, Bottom: bottom})
	if len(part.Lanes) >= 15 || len(part.Lanes) < 11 {
		t.Fatalf("%d lanes for an 11-row window", len(part.Lanes))
	}
	if part.Height != all.Height {
		t.Errorf("height %v, want %v", part.Height, all.Height)
	}
	for _, l := range part.Lanes {
		if l.Hit.Max.Y <= top || l.Hit.Min.Y >= bottom {
			t.Errorf("%s outside the window", l.Lane.ID)
		}
		for _, f := range all.Lanes {
			if f.Lane.ID == l.Lane.ID && !reflect.DeepEqual(f, l) {
				t.Errorf("%s laid out differently in a window", l.Lane.ID)
			}
		}
	}
}

func TestShortenMeasuresFewPrefixes(t *testing.T) {
	s := strings.Repeat("Wide tables scroll sideways ", 36) // about 1000 bytes
	calls := 0
	measure := func(s string) float32 { calls++; return 7 * float32(utf8.RuneCountInString(s)) }
	got := shorten(s, 300, measure)
	if measure(got) > 300 || !strings.HasSuffix(got, "…") {
		t.Errorf("shorten = %q (%v dp), want a cut that fits", got, measure(got))
	}
	if n := utf8.RuneCountInString(got); n != 42 {
		t.Errorf("kept %d runes, want 42 (41 and the ellipsis)", n)
	}
	if calls > 20 {
		t.Errorf("shorten measured %d prefixes, want O(log n)", calls)
	}
	if got := shorten("abc", 5, measure); got != "" {
		t.Errorf("shorten into no room = %q, want empty", got)
	}
}

func TestMessagePillsAlignWithOwnerGroups(t *testing.T) {
	f := newFx()
	f.tab("orch-pitwall", "", "/repo-a", "main")
	f.tab("orch-arke", "", "/repo-b", "main")
	// orch-pitwall owns 3 workers across two repos; orch-arke owns 2 workers in /repo-b plus 1 in /repo-a.
	f.tab("p1", "orch-pitwall", "/repo-promo", "master")
	f.tab("p2", "orch-pitwall", "/repo-a", "eng-1")
	f.tab("a0", "orch-arke", "/repo-a", "eng-a0")
	f.tab("p3", "orch-pitwall", "/repo-a", "eng-2")
	f.tab("a1", "orch-arke", "/repo-b", "eng-3")
	f.tab("a2", "orch-arke", "/repo-b", "eng-4")
	for _, id := range []string{"p1", "p2", "p3", "a0", "a1", "a2"} {
		f.act(id, model.StateWorking)
	}
	g := f.build()
	d := Layout(g, Options{Messages: true})

	// Lanes in the shared /repo-a OwnGroup stay grouped by orchestrator (orch-pitwall before orch-arke).
	var sharedOwners []string
	for _, r := range g.Repos {
		if r.Root == "/repo-a" {
			for _, l := range r.Groups[0].Lanes {
				sharedOwners = append(sharedOwners, l.Owner)
			}
		}
	}
	wantOwners := []string{"orch-pitwall", "orch-pitwall", "orch-arke"}
	if !reflect.DeepEqual(sharedOwners, wantOwners) {
		t.Fatalf("shared repo owners = %v, want contiguous %v", sharedOwners, wantOwners)
	}

	span := map[string][2]float32{}
	maxLaneY := float32(0)
	for _, lb := range d.Lanes {
		maxLaneY = max(maxLaneY, lb.Y)
		if sp, ok := span[lb.Lane.Owner]; ok {
			span[lb.Lane.Owner] = [2]float32{min(sp[0], lb.Y), max(sp[1], lb.Y)}
		} else {
			span[lb.Lane.Owner] = [2]float32{lb.Y, lb.Y}
		}
	}
	nodes := map[string]Node{}
	for _, n := range d.Nodes {
		nodes[n.ID] = n
	}
	for _, id := range []string{"orch-pitwall", "orch-arke"} {
		n, ok := nodes[id]
		if !ok {
			t.Fatalf("missing pill for orchestrator %s", id)
		}
		sp := span[id]
		wantY := (sp[0] + sp[1]) / 2
		if n.At.Y != wantY {
			t.Errorf("%s pill at y=%v, want midpoint %v of rows [%v, %v]", id, n.At.Y, wantY, sp[0], sp[1])
		}
	}
	if nodes["orch-pitwall"].Box.Max.Y >= nodes["orch-arke"].Box.Min.Y {
		t.Errorf("orchestrator pills overlap: pitwall=%v arke=%v", nodes["orch-pitwall"].Box, nodes["orch-arke"].Box)
	}
	if nodes[NodeYou].Box.Min.Y <= maxLaneY {
		t.Errorf("You pill top %v sits beside worker rows (last row y=%v)", nodes[NodeYou].Box.Min.Y, maxLaneY)
	}
	if nodes[NodePitwall].Box.Min.Y <= nodes[NodeYou].Box.Max.Y {
		t.Errorf("Pitwall pill %v overlaps You pill %v", nodes[NodePitwall].Box, nodes[NodeYou].Box)
	}
}

func TestFreeRight(t *testing.T) {
	d := Diagram{Width: 500,
		Lanes: []LaneBox{{Path: []Point{{100, 0}, {100, 100}}}},
		Rings: []RingBox{
			{At: Point{300, 45}, Label: Rect{Point{284, 58}, Point{344, 74}}},
			{At: Point{200, 120}, Bar: [2]Point{{200, 20}, {200, 111}}, HasBar: true},
		},
		Rails: []Rail{{X: 450, Y0: 0, Y1: 200}, {X: 250, Y0: 300, Y1: 400}},
	}
	band := func(x float32) Rect { return Rect{Point{x, 40}, Point{d.Width, 50}} }
	for _, tc := range []struct {
		x, want float32
	}{
		{10, 100 - labelGap},          // a lane's line
		{110, 198 - labelGap},         // the bar down to a stacked ring
		{210, 300 - ringR - labelGap}, // a ring; the rail at 250 ends above
		{320, 446 - labelGap},         // the rail
		{460, 500},                    // nothing: the map's edge
	} {
		if got := d.FreeRight(band(tc.x)); got != tc.want {
			t.Errorf("from %v: %v, want %v", tc.x, got, tc.want)
		}
	}
	// The ring's "#PR" sits under it, so a band there stops at the label.
	if got := d.FreeRight(Rect{Point{210, 60}, Point{500, 70}}); got != 284-labelGap {
		t.Errorf("under the ring: %v, want %v", got, 284-labelGap)
	}
	// A band that starts inside the label has no room at all.
	if got := d.FreeRight(Rect{Point{290, 60}, Point{500, 70}}); got != 284-labelGap {
		t.Errorf("inside the label: %v, want %v", got, 284-labelGap)
	}
}

func TestBranchWords(t *testing.T) {
	for _, tc := range []struct{ branch, ticket, want string }{
		{"eng-3600-empty-chat", "ENG-3600", "Empty chat"},
		{"eng-3600", "ENG-3600", ""},
		{"fix_login-redirect", "", "Fix login redirect"},
		{"eng-3600-élan", "ENG-3600", "Élan"},
		{"eng-36", "ENG-3600", "Eng 36"},
		{"eng-36000-foo", "ENG-3600", "Eng 36000 foo"},
		{"eng-3600_foo", "ENG-3600", "Foo"},
	} {
		if got := branchWords(tc.branch, tc.ticket); got != tc.want {
			t.Errorf("branchWords(%q, %q) = %q, want %q", tc.branch, tc.ticket, got, tc.want)
		}
	}
}

// TestLaneBlocks checks that each lane is one block: its title row and
// line inside it, 16 dp to the next block, taller with earlier stages to
// write under its line, and a header row that counts the group.
func TestLaneBlocks(t *testing.T) {
	one := &Lane{ID: "one", Ticket: "ENG-1", Title: "One stage", Stage: StageWorking, State: model.LaneWorking}
	two := &Lane{ID: "two", Ticket: "ENG-2", Title: "Two stages", Stage: StagePR, State: model.LaneWorking, StageIndex: 1,
		Stages: []StageInfo{{Agent: "engineer"}, {Agent: "reviewer", At: StagePR}}}
	last := &Lane{ID: "last", Branch: "n3-sidebar", Title: "Sidebar host sections", Stage: StageWorking, State: model.LaneWorking}
	g := Graph{Repos: []Repo{{Root: "/r", Base: "main", Groups: []Group{{Name: OwnGroup, Lanes: []*Lane{one, two, last}}}}}}
	d := Layout(g, Options{Width: 1000})
	if len(d.Lanes) != 3 || len(d.Headers) != 1 {
		t.Fatalf("%d lanes, %d headers", len(d.Lanes), len(d.Headers))
	}
	if h := d.Headers[0]; h.Count != 3 || h.Box.Max.Y > d.Lanes[0].Hit.Min.Y {
		t.Errorf("header %+v, want a count of 3 in a row above the first block %v", h, d.Lanes[0].Hit)
	}
	if got := d.Lanes[1].Y - d.Lanes[0].Y; got != BlockH+BlockGap {
		t.Errorf("one stage to the next lane: %v, want %v", got, BlockH+BlockGap)
	}
	if got := d.Lanes[2].Y - d.Lanes[1].Y; got != BlockStagesH+BlockGap {
		t.Errorf("earlier stages to the next lane: %v, want %v", got, BlockStagesH+BlockGap)
	}
	if len(one.EarlierStages()) != 0 || len(two.EarlierStages()) != 1 {
		t.Errorf("earlier stages: one %d, two %d; want 0 and 1", len(one.EarlierStages()), len(two.EarlierStages()))
	}
	for i, lb := range d.Lanes {
		if top := lb.Y - TitleDrop; lb.Label.Box.Min.Y < lb.Hit.Min.Y || lb.Label.Box.Max.Y > lb.Y || lb.Hit.Min.Y > top-6 || lb.Hit.Max.Y < top+BlockHeight(lb.Lane) {
			t.Errorf("%s: label %v, line %v, block %v; want the title row above the line, both in the block", lb.Lane.ID, lb.Label.Box, lb.Y, lb.Hit)
		}
		if i+1 < len(d.Lanes) {
			next := d.Lanes[i+1]
			if gap := next.Hit.Min.Y - lb.Hit.Max.Y; gap <= 0 {
				t.Errorf("%s's block overlaps %s's by %v", lb.Lane.ID, next.Lane.ID, -gap)
			}
			if d := next.Label.Box.Min.Y - lb.Y; d < 2*TitleDrop-BlockH {
				t.Errorf("%s's title is %v under %s's line, too close to read as its own", next.Lane.ID, d, lb.Lane.ID)
			}
		}
	}
	// Titles line up in a column past the widest ticket.
	if a, b := d.Lanes[0].Label, d.Lanes[2].Label; a.TitleX != b.TitleX || b.Ticket != "n3-sidebar" || b.Title != "Sidebar host sections" {
		t.Errorf("titles at %v and %v (%q %q), want one column", a.TitleX, b.TitleX, b.Ticket, b.Title)
	}
}

// TestClipMatchesWindowedLayout: clipping the whole diagram to a window
// keeps what Layout with that window places, so a view laid out once can
// clip instead of laying out again.
func TestClipMatchesWindowedLayout(t *testing.T) {
	f := many(30)
	f.tab("p", "", "/q", "main")
	f.tab("x", "p", "/q", "x")
	g := f.build()
	for _, msgs := range []bool{false, true} {
		o := Options{Width: 900, Messages: msgs}
		all := Layout(g, o)
		for top := float32(-40); top < all.Height+40; top += 37 {
			for _, h := range []float32{-top, 1, 60, 400} {
				w := o
				w.Top, w.Bottom = top, top+h
				if got, want := all.Clip(w.Top, w.Bottom), Layout(g, w); !reflect.DeepEqual(got, want) {
					t.Fatalf("messages %v, window %v..%v: clip %+v, want %+v", msgs, w.Top, w.Bottom, got, want)
				}
			}
		}
	}
}
