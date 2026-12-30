package config

import "fmt"

// MachineLoad modes for [sidebar] machine_load.
const (
	MachineLoadAlways = "always"
	MachineLoadWarn   = "warn"
	MachineLoadOff    = "off"
)

// Sidebar is [sidebar]: the tree or the inbox, and how the inbox sorts.
type Sidebar struct {
	View            string   `toml:"view" enum:"tree,inbox" doc:"tree lists tabs under their groups; inbox lists every agent tab in one list by what it needs from you: Pinned, Waiting on you, Working, Snoozed and Settled. The sidebar's header switches between them too. See docs/usage.md, The inbox"`
	Workers         string   `toml:"workers" enum:"folded,separate" doc:"folded lists the tabs an agent opened as compact sub-rows of its tab's row, with a count; separate gives each its own row under its tab, behind a bar of their states, and its own row in the inbox. See docs/usage.md, Workers"`
	MachineLoad     string   `toml:"machine_load" enum:"always,warn,off" doc:"When to show CPU, memory and disk for each machine at the foot of the sidebar. always shows the strip and warning cards; warn shows them only while a machine is overloaded; off hides all load UI"`
	WorkingShelf    *bool    `toml:"working_shelf" doc:"In the inbox, move tabs whose agent works now to their own Working section, out of Waiting on you"`
	Sessions        *bool    `toml:"sessions" doc:"Show host headings and sessions above the tabs in a window with several hosts. Off keeps the agents waiting on you"`
	SessionPreview  *bool    `toml:"session_preview" doc:"Hover a session in the host list to preview its tabs, most urgent first"`
	Ports           *bool    `toml:"ports" doc:"Show the port of a tab's dev server on its row, such as :3010. A click opens it. When off, a worktree's ports are still in the hover card, and a chat's servers in its side panel"`
	SettleAfterDays *float64 `toml:"settle_after_days" min:"0" max:"365" doc:"Settle a tab after this many days without agent activity: it moves to the inbox's Settled section. 0 never settles one on its own. Pinned and snoozed tabs stay"`
	SettleOnMerge   *bool    `toml:"settle_on_merge" doc:"Settle a tab once pitwall sees its pull request merge. Pinned tabs stay"`
}

// DefaultSettleAfterDays is [sidebar] settle_after_days's default.
const DefaultSettleAfterDays = 3

// SidebarSettings is [sidebar] resolved.
type SidebarSettings struct {
	Inbox           bool   // view = "inbox"
	SeparateWorkers bool   // workers = "separate"
	MachineLoad     string // "always", "warn" or "off"
	WorkingShelf    bool
	Sessions        bool
	SessionPreview  bool
	Ports           bool
	SettleAfterDays int // 0 never
	SettleOnMerge   bool
}

func defaultSidebar() Sidebar {
	on, days := true, float64(DefaultSettleAfterDays)
	return Sidebar{View: "tree", Workers: "folded", MachineLoad: MachineLoadAlways, WorkingShelf: &on, Sessions: &on, SessionPreview: &on, Ports: &on, SettleAfterDays: &days, SettleOnMerge: &on}
}

// resolveSidebar fills in [sidebar]'s values from c.
func resolveSidebar(c Sidebar) (SidebarSettings, []issue) {
	s := SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: c.WorkingShelf == nil || *c.WorkingShelf, SettleAfterDays: DefaultSettleAfterDays,
		Sessions:       c.Sessions == nil || *c.Sessions,
		SessionPreview: c.SessionPreview == nil || *c.SessionPreview,
		Ports:          c.Ports == nil || *c.Ports,
		SettleOnMerge:  c.SettleOnMerge == nil || *c.SettleOnMerge}
	var out []issue
	switch c.View {
	case "", "tree":
	case "inbox":
		s.Inbox = true
	default:
		out = append(out, issue{"sidebar.view", fmt.Sprintf("%q is not tree or inbox; using tree", c.View)})
	}
	switch c.Workers {
	case "", "folded":
	case "separate":
		s.SeparateWorkers = true
	default:
		out = append(out, issue{"sidebar.workers", fmt.Sprintf("%q is not folded or separate; using folded", c.Workers)})
	}
	switch c.MachineLoad {
	case "", MachineLoadAlways:
	case MachineLoadWarn, MachineLoadOff:
		s.MachineLoad = c.MachineLoad
	default:
		out = append(out, issue{"sidebar.machine_load", fmt.Sprintf("%q is not always, warn or off; using always", c.MachineLoad)})
	}
	if d := c.SettleAfterDays; d != nil {
		if *d < 0 || *d > 365 || *d != float64(int(*d)) {
			out = append(out, issue{"sidebar.settle_after_days", fmt.Sprintf("%g is not a whole number from 0 to 365", *d)})
		} else {
			s.SettleAfterDays = int(*d)
		}
	}
	return s, out
}
