package fleet

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Map geometry in dp, from the approved A+ mockup.
const (
	MinWidth   = 560 // the map without the node column; fits a 692 dp pane
	NodeColumn = 190 // the message nodes' column, left of the map when Messages is on
	Pitch      = 60  // lane to lane: the label above the line, hand-offs below
	headerTop  = 60  // first group header's baseline
	laneDrop   = 36  // header baseline to its first lane
	groupGap   = 54  // last lane to the next header's baseline
	repoGap    = 40  // extra space above a repo after the first
	leftPad    = 30  // map edge to the Claimed station
	rightPad   = 70  // base rail to the map's right edge
	joinRise   = 40  // the 45 degree join into the base rail
	ringR      = 11
	iconW      = 23 // the agent mark and its gap before a label's text
	labelGap   = 8
	hitHalf    = Pitch / 2
)

// stationFrac places each stage between Claimed (0) and the rail (1).
var stationFrac = [...]float32{
	StageClaimed: 0, StageWorking: 150.0 / 740, StagePushed: 310.0 / 740,
	StagePR: 460.0 / 740, StageCI: 600.0 / 740, StageMerged: 1,
}

// Point and Rect are in dp, y down.
type Point struct{ X, Y float32 }

type Rect struct{ Min, Max Point }

// Overlaps reports whether r and o share area; touching edges do not.
func (r Rect) Overlaps(o Rect) bool {
	return r.Min.X < o.Max.X && o.Min.X < r.Max.X && r.Min.Y < o.Max.Y && o.Min.Y < r.Max.Y
}

func (r Rect) Contains(p Point) bool {
	return p.X >= r.Min.X && p.X < r.Max.X && p.Y >= r.Min.Y && p.Y < r.Max.Y
}

// Options shape a layout.
type Options struct {
	Width    float32 // the space available; the map is never narrower than MinWidth
	Messages bool    // reserve the node column
	// Top and Bottom are the visible y range; Bottom 0 shows everything.
	// Only lanes, rings and headers that reach into it are returned.
	Top, Bottom float32
	// Measure returns a text's width in dp; nil estimates 7 dp a rune.
	Measure func(string) float32
}

// Station is a stage's column.
type Station struct {
	Stage Stage
	Name  string
	X     float32
}

// Rail is a repo's base branch line.
type Rail struct {
	Root, Base string
	X, Y0, Y1  float32
	Label      Point // the base name, centered
}

// Header is a group's title.
type Header struct {
	Text string
	PR   int
	At   Point // baseline start
	Box  Rect
	// Floor is the top of its first row's line, where its mask stops.
	Floor float32
}

// Label is a lane's text above its line, fitted to the room it has. The
// map draws the driver and every stage's agent under the line, as
// hand-offs, so Driver is the lane's DriverText and takes no room in Box.
type Label struct {
	Box                   Rect // the agent mark included
	Ticket, Title, Driver string
}

// LaneBox is a laid out lane.
type LaneBox struct {
	Lane  *Lane
	Y     float32
	Path  []Point // Claimed to its ring, or into the rail
	Label Label
	Wait  Rect // a queued lane's "waits for" text, else zero
	Hit   Rect
}

// RingBox is a laid out pull request ring.
type RingBox struct {
	Ring   *Ring
	At     Point
	Label  Rect    // "#651" under the ring
	Tail   []Point // the bottom ring's line into the rail
	Bar    [2]Point
	HasBar bool // a dashed bar up to the ring it is stacked on
	Hit    Rect
}

// Node is a message actor in the node column.
type Node struct {
	ID, Name string
	At       Point
	Box      Rect
}

// Diagram is the map's geometry.
type Diagram struct {
	Width, Height float32
	Stations      []Station
	Rails         []Rail
	Headers       []Header
	Lanes         []LaneBox
	Rings         []RingBox
	Nodes         []Node

	stageX [StageMerged + 1]float32
	anchor map[string]Point
}

// Node ids for the two actors that are not tabs.
const (
	NodeYou     = "you"
	NodePitwall = "pitwall"
)

// HasCIHatch reports whether the map draws a hatch for the lane's own CI.
func (l *Lane) HasCIHatch() bool {
	return !l.Queued && l.Land == LandOwn && l.Ring != nil && l.Ring.CI == model.CheckPending &&
		l.Stage == StageCI && l.Attention == AttentionNone
}

// Layout places g. The same graph and options give the same diagram.
func Layout(g Graph, o Options) Diagram {
	measure := o.Measure
	if measure == nil {
		measure = func(s string) float32 { return 7 * float32(utf8.RuneCountInString(s)) }
	}
	left := float32(0)
	if o.Messages {
		left = NodeColumn
	}
	mapW := max(MinWidth, o.Width-left)
	d := Diagram{Width: left + mapW, anchor: map[string]Point{}}
	for s := StageClaimed; s <= StageMerged; s++ {
		d.stageX[s] = left + leftPad + stationFrac[s]*(mapW-leftPad-rightPad)
	}
	for s, n := range []string{StageClaimed: "Claimed", StageWorking: "Working", StagePushed: "Pushed", StagePR: "PR", StageCI: "CI"} {
		if n != "" {
			d.Stations = append(d.Stations, Station{Stage: Stage(s), Name: n, X: d.stageX[s]})
		}
	}
	cx, prX, baseX := d.stageX[StageClaimed], d.stageX[StagePR], d.stageX[StageMerged]
	visible := func(y0, y1 float32) bool { return o.Bottom == 0 || y1 > o.Top && y0 < o.Bottom }
	pathVisible := func(path []Point) bool {
		for i := 1; i < len(path); i++ {
			a, b := path[i-1].Y, path[i].Y
			if visible(min(a, b), max(a, b)) {
				return true
			}
		}
		return false
	}
	rail := func(y float32) []Point { return []Point{{baseX - joinRise, y}, {baseX, y - joinRise}} }

	y := float32(headerTop)
	ownerSpan := map[string][2]float32{}
	rowsBottom := float32(0)
	for ri, repo := range g.Repos {
		if ri > 0 {
			y += repoGap
		}
		r := Rail{Root: repo.Root, Base: repo.Base, X: baseX, Y0: y - 10, Label: Point{baseX, y - 30}}
		for _, gr := range repo.Groups {
			h := Header{Text: gr.Name, At: Point{cx, y}, Floor: y + laneDrop - 5}
			if gr.Ring != nil {
				h.PR = gr.Ring.PR
			}
			h.Box = Rect{Point{cx, y - 14}, Point{cx + measure(h.Text), y + 4}}
			if visible(h.Box.Min.Y, h.Box.Max.Y) {
				d.Headers = append(d.Headers, h)
			}
			// A ring without a direct lane needs its own row before its children.
			ys := map[*Lane]float32{}
			ringY := map[*Ring]float32{}
			members := map[*Ring][]*Lane{}
			direct, seen := map[*Ring]bool{}, map[*Ring]bool{}
			var ringOrder []*Ring
			for _, l := range gr.Lanes {
				direct[l.Ring] = true
			}
			nextY := y + laneDrop
			row := func() float32 {
				y = nextY
				nextY += Pitch
				return y
			}
			for _, l := range gr.Lanes {
				var chain []*Ring
				for rg := l.Ring; rg != nil && !seen[rg]; rg = rg.Under {
					seen[rg] = true
					chain = append(chain, rg)
				}
				for _, rg := range slices.Backward(chain) {
					ringOrder = append(ringOrder, rg)
					if !direct[rg] {
						ringY[rg] = row()
					}
				}
				ys[l] = row()
				if l.Land == LandGroup {
					members[l.Ring] = append(members[l.Ring], l)
				} else if l.Land == LandOwn {
					ringY[l.Ring] = y
				}
			}
			for rg, ms := range members {
				ringY[rg] = ys[ms[(len(ms)-1)/2]]
			}
			var paths [][]Point
			for _, l := range gr.Lanes {
				ly := ys[l]
				var p []Point
				switch {
				case l.Land == LandGroup:
					ry := ringY[l.Ring]
					bx := max(prX-abs(ly-ry), d.stageX[StageWorking])
					p = []Point{{cx, ly}, {prX, ry}}
					if ly != ry {
						p = []Point{{cx, ly}, {bx, ly}, {prX, ry}}
					}
				case l.Land == LandOwn && l.Ring.Under != nil:
					p = []Point{{cx, ly}, {prX, ly}}
				default:
					p = append([]Point{{cx, ly}}, rail(ly)...)
				}
				paths = append(paths, p)
			}
			var obstacles []Rect
			for _, rg := range ringOrder {
				at := Point{prX, ringY[rg]}
				rb := RingBox{Ring: rg, At: at, Label: Rect{Point{prX - 16, at.Y + 13}, Point{prX + 44, at.Y + 29}},
					Hit: Rect{Point{prX - 14, at.Y - 14}, Point{prX + 14, at.Y + 14}}}
				if rg.Under == nil {
					if rg.Group || !direct[rg] {
						rb.Tail = append([]Point{at}, rail(at.Y)...)
					}
				} else if uy, ok := ringY[rg.Under]; ok {
					rb.Bar, rb.HasBar = [2]Point{{prX, min(uy, at.Y) + ringR}, {prX, max(uy, at.Y) - 9}}, true
				}
				obstacles = append(obstacles, rb.obstacles()...)
				if len(rb.Tail) > 0 {
					paths = append(paths, rb.Tail)
				}
				d.anchor["ring:"+rg.Branch] = at
				if visible(at.Y-hitHalf, rb.Label.Max.Y) || pathVisible(rb.Tail) ||
					rb.HasBar && visible(rb.Bar[0].Y, rb.Bar[1].Y) {
					d.Rings = append(d.Rings, rb)
				}
			}
			for i, l := range gr.Lanes {
				ly := ys[l]
				if sp, ok := ownerSpan[l.Owner]; ok {
					ownerSpan[l.Owner] = [2]float32{min(sp[0], ly), max(sp[1], ly)}
				} else {
					ownerSpan[l.Owner] = [2]float32{ly, ly}
				}
				rowsBottom = max(rowsBottom, ly)
				end := paths[i][len(paths[i])-1]
				hitX := maxX(paths[i])
				if l.HasCIHatch() && l.Ring.Under != nil {
					// The hatch extends beyond the route of a stacked lane.
					hitX = max(hitX, d.stageX[StageCI])
				}
				lb := LaneBox{Lane: l, Y: ly, Path: paths[i],
					Hit: Rect{Point{cx - 12, ly - hitHalf}, Point{hitX + 12, ly + hitHalf}}}
				d.anchor[l.ID] = Point{min(d.StageX(l.Stage), end.X), ly}
				switch l.Stage {
				case StageMerged:
					d.anchor[l.ID] = end
				case StageQueued:
					d.anchor[l.ID] = Point{cx, ly}
				}
				if !visible(lb.Hit.Min.Y, lb.Hit.Max.Y) && !pathVisible(lb.Path) {
					continue
				}
				band := Rect{Point{cx, ly - 27}, Point{d.Width, ly - 9}}
				// Past the PR station, trains' text runs under the lane above.
				right := min(prX-ringR-labelGap, freeRight(band, paths, obstacles))
				lb.Label = fit(l, band, right, measure)
				if l.Queued {
					w := measure(l.WaitText())
					lb.Wait = Rect{Point{cx + 18, ly - 7}, Point{min(cx+18+w, prX-ringR-labelGap), ly + 9}}
				}
				d.Lanes = append(d.Lanes, lb)
			}
			y += groupGap
		}
		r.Y1 = y - groupGap + 20
		d.Rails = append(d.Rails, r)
	}
	d.Height = y - groupGap + 40
	if o.Messages {
		const (
			nodeHalfH = float32(21)
			nodeGap   = float32(10)
		)
		place := func(id, name string, atY float32) {
			at := Point{84, atY}
			n := Node{ID: id, Name: name, At: at, Box: Rect{Point{12, atY - nodeHalfH}, Point{156, atY + nodeHalfH}}}
			d.anchor[id] = Point{156, atY}
			if visible(n.Box.Min.Y, n.Box.Max.Y) {
				d.Nodes = append(d.Nodes, n)
			}
		}
		// Place each orchestrator pill centered on its own rows so pills align
		// with their groups, then place You and Pitwall below all worker rows.
		prevBottom := float32(headerTop - 16)
		for _, or := range g.Orchestrators {
			var atY float32
			if sp, ok := ownerSpan[or.ID]; ok {
				atY = (sp[0] + sp[1]) / 2
			} else {
				atY = max(float32(headerTop+laneDrop), prevBottom+nodeGap+nodeHalfH)
			}
			atY = max(atY, prevBottom+nodeGap+nodeHalfH)
			place(or.ID, or.Name, atY)
			prevBottom = atY + nodeHalfH
		}
		sepY := float32(headerTop)
		if rowsBottom > 0 || len(g.Orchestrators) > 0 {
			sepY = max(rowsBottom+20, prevBottom+16)
		}
		youY := sepY + 26
		pitY := youY + 2*nodeHalfH + nodeGap
		place(NodeYou, NodeYou, youY)
		place(NodePitwall, NodePitwall, pitY)
		d.Height = max(d.Height, pitY+nodeHalfH+14)
	}
	return d
}

// StageX is the x of a stage's station; Merged is the base rail.
func (d *Diagram) StageX(s Stage) float32 {
	if s < StageClaimed {
		s = StageClaimed
	}
	return d.stageX[s]
}

// Anchor is where a message arrow meets id: a node's edge, or a lane at its
// stage. ok is false for an id the diagram does not hold.
func (d *Diagram) Anchor(id string) (Point, bool) {
	p, ok := d.anchor[id]
	return p, ok
}

// HitKind says what a point hit.
type HitKind int

const (
	HitNone HitKind = iota
	HitLane
	HitRing
	HitNode
)

// Hit is what lies under a point.
type Hit struct {
	Kind HitKind
	Lane *Lane
	Ring *Ring
	Node string
}

// Hit returns what is at p: a ring before the lane it sits on, a label
// before a line.
func (d *Diagram) Hit(p Point) Hit {
	for _, n := range d.Nodes {
		if n.Box.Contains(p) {
			return Hit{Kind: HitNode, Node: n.ID}
		}
	}
	for _, r := range d.Rings {
		if r.Hit.Contains(p) {
			return Hit{Kind: HitRing, Ring: r.Ring}
		}
	}
	// A label wins over a line passing within reach of its end.
	for _, l := range d.Lanes {
		if l.Label.Box.Contains(p) {
			return Hit{Kind: HitLane, Lane: l.Lane}
		}
	}
	var closest *Lane
	best := float32(13 * 13)
	for _, l := range d.Lanes {
		for i := 1; i < len(l.Path); i++ {
			if dist := segmentDistanceSquared(p, l.Path[i-1], l.Path[i]); dist < best {
				best, closest = dist, l.Lane
			}
		}
	}
	if closest != nil {
		return Hit{Kind: HitLane, Lane: closest}
	}
	for _, l := range d.Lanes {
		if l.Hit.Contains(p) {
			return Hit{Kind: HitLane, Lane: l.Lane}
		}
	}
	return Hit{}
}

func segmentDistanceSquared(p, a, b Point) float32 {
	dx, dy := b.X-a.X, b.Y-a.Y
	t := float32(0)
	if length := dx*dx + dy*dy; length > 0 {
		t = min(1, max(0, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/length))
	}
	x, y := p.X-(a.X+t*dx), p.Y-(a.Y+t*dy)
	return x*x + y*y
}

// DriverText is the lane's driver for its label, "old -> new" after a
// respawn.
func (l *Lane) DriverText() string {
	cur := l.Driver.Model
	if cur == "" {
		cur = l.Driver.Preset
	} else if l.Driver.Effort != "" {
		cur += " " + l.Driver.Effort
	}
	if l.Driver.PrevModel != "" || l.Driver.PrevPreset != "" {
		prev := l.Driver.PrevModel
		if prev == "" {
			prev = l.Driver.PrevPreset
		}
		return prev + " -> " + cur
	}
	return cur
}

// WaitText says what a queued lane waits for: "waits for ENG-3533 to merge".
func (l *Lane) WaitText() string {
	if len(l.WaitsFor) == 0 {
		return "queued"
	}
	var parts []string
	for _, w := range l.WaitsFor {
		who := w.Ticket
		if who == "" {
			who = w.Task
		}
		switch w.Until {
		case model.WaitPR:
			parts = append(parts, who+" to open a PR")
		case model.WaitCI:
			parts = append(parts, who+" to pass CI")
		default:
			parts = append(parts, who+" to merge")
		}
	}
	return "waits for " + strings.Join(parts, ", ")
}

// FreeRight is how far right text in band can reach before another
// lane's line, a ring, a ring's "#PR" or the base rail crosses it.
func (d *Diagram) FreeRight(band Rect) float32 {
	var paths [][]Point
	var obstacles []Rect
	for _, l := range d.Lanes {
		paths = append(paths, l.Path)
	}
	for _, r := range d.Rings {
		paths = append(paths, r.Tail)
		obstacles = append(append(obstacles, r.Label), r.obstacles()...)
	}
	for _, r := range d.Rails {
		if r.Y1 > band.Min.Y && r.Y0 < band.Max.Y {
			obstacles = append(obstacles, Rect{Point{r.X - 4, r.Y0}, Point{r.X + 4, r.Y1}})
		}
	}
	return freeRight(band, paths, obstacles)
}

// obstacles are what a label must stop short of at r: the ring and the
// bar to the ring it stacks on.
func (r RingBox) obstacles() []Rect {
	o := []Rect{{Point{r.At.X - ringR, r.At.Y - ringR}, Point{r.At.X + ringR, r.At.Y + ringR}}}
	if r.HasBar {
		o = append(o, Rect{Point{r.At.X - 2, r.Bar[0].Y}, Point{r.At.X + 2, r.Bar[1].Y}})
	}
	return o
}

// freeRight is how far right a label in band can reach before a line or
// obstacle crosses it.
func freeRight(band Rect, paths [][]Point, obstacles []Rect) float32 {
	right := band.Max.X
	for _, p := range paths {
		for i := 1; i < len(p); i++ {
			if x, ok := segMinX(p[i-1], p[i], band.Min.Y, band.Max.Y); ok && x > band.Min.X {
				right = min(right, x-labelGap)
			}
		}
	}
	for _, r := range obstacles {
		if r.Max.Y > band.Min.Y && r.Min.Y < band.Max.Y && r.Max.X > band.Min.X {
			right = min(right, r.Min.X-labelGap)
		}
	}
	return right
}

// segMinX is the least x of segment ab between y0 and y1.
func segMinX(a, b Point, y0, y1 float32) (float32, bool) {
	if a.Y == b.Y {
		if a.Y > y0 && a.Y < y1 {
			return min(a.X, b.X), true
		}
		return 0, false
	}
	lo, hi := max(min(a.Y, b.Y), y0), min(max(a.Y, b.Y), y1)
	if lo > hi {
		return 0, false
	}
	at := func(y float32) float32 { return a.X + (b.X-a.X)*(y-a.Y)/(b.Y-a.Y) }
	return min(at(lo), at(hi)), true
}

// LaneIconW is the dp width reserved ahead of a lane's label text for its
// agent mark or the current stage's face.
func LaneIconW(l *Lane) float32 {
	if l == nil || (l.Agent == "" && l.Face == nil) {
		return iconW
	}
	return 27 // 20dp face + 7dp gap
}

// fit shortens the title, then drops it, then shortens the ticket, until
// the label fits between band's left and right. A title that only repeats
// the branch reads as words, "Empty chat" for eng-3600-empty-chat.
func fit(l *Lane, band Rect, right float32, measure func(string) float32) Label {
	iw := LaneIconW(l)
	room := right - band.Min.X - iw
	lb := Label{Ticket: l.Ticket, Title: l.Title, Driver: l.DriverText()}
	if lb.Ticket == "" {
		lb.Ticket = l.Branch
	}
	if l.Branch != "" && strings.EqualFold(lb.Title, l.Branch) {
		lb.Title = "" // with no ticket the branch is already the label's ticket
		if l.Ticket != "" {
			lb.Title = branchWords(l.Branch, l.Ticket)
		}
	}
	if strings.EqualFold(lb.Title, lb.Ticket) {
		lb.Title = ""
	}
	full := lb.Title
	width := func(lb Label) float32 {
		w := measure(lb.Ticket)
		if lb.Title != "" {
			w += labelGap + measure(lb.Title)
		}
		return w
	}
	if width(lb) > room {
		lb.Title = shorten(full, room-(width(Label{Ticket: lb.Ticket})+labelGap), measure)
	}
	if width(lb) > room {
		lb.Title = ""
		lb.Ticket = shorten(lb.Ticket, room, measure)
	}
	lb.Box = Rect{band.Min, Point{band.Min.X + iw + width(lb), band.Max.Y}}
	if lb.Ticket == "" && lb.Title == "" {
		lb.Box.Max.X = band.Min.X + min(iw, max(0, right-band.Min.X))
	}
	return lb
}

// branchWords is branch as a title: the ticket prefix dropped, dashes as
// spaces, the first letter upper case. "" when only the ticket was there.
func branchWords(branch, ticket string) string {
	s := branch
	if ticket != "" {
		// The ticket is a whole word: "eng-36000-x" keeps its digits.
		if n := len(ticket); len(s) >= n && strings.EqualFold(s[:n], ticket) && (len(s) == n || s[n] == '-' || s[n] == '_') {
			s = s[n:]
		}
	} else if rest, ok := cutBranchTicket(s); ok {
		s = rest
	}
	s = strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(s))
	if s == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(s)
	return strings.ToUpper(string(r)) + s[n:]
}

// cutBranchTicket strips a leading "<letters><alnum>-<digits>" ticket prefix
// when followed by a separator (e.g. "eng-3722-turn-nav" -> "turn-nav").
func cutBranchTicket(s string) (string, bool) {
	dash := strings.IndexByte(s, '-')
	if dash < 2 {
		return "", false
	}
	if c := s[0]; !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return "", false
	}
	for i := 1; i < dash; i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return "", false
		}
	}
	i := dash + 1
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == dash+1 {
		return "", false
	}
	if i < len(s) && (s[i] == '-' || s[i] == '_') {
		return s[i+1:], true
	}
	return "", false
}

// shorten cuts s and adds an ellipsis so it fits w, or returns "". It
// measures O(log n) prefixes, so a long title stays cheap.
func shorten(s string, w float32, measure func(string) float32) string {
	if measure(s) <= w {
		return s
	}
	r := []rune(s)
	lo, hi := 0, len(r)-1 // the longest prefix that fits is in [lo, hi]
	for lo < hi {
		n := (lo + hi + 1) / 2
		if measure(string(r[:n])+"…") <= w {
			lo = n
		} else {
			hi = n - 1
		}
	}
	if lo == 0 {
		return ""
	}
	return string(r[:lo]) + "…"
}

func abs(v float32) float32 { return float32(math.Abs(float64(v))) }

func maxX(p []Point) float32 {
	m := p[0].X
	for _, q := range p {
		m = max(m, q.X)
	}
	return m
}
