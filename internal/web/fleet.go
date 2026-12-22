package web

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// FleetReader can read plans and watch for changes without mutating the daemon.
type FleetReader interface {
	FleetState() model.State
	Watch(changed func(), exited func(string, int)) (stop func())
}

type fleetControl interface {
	PatchFleet(owner string, patch model.FleetPatch) error
	ClearFleet(owner string)
	ChooseFleet(session, owner string) error
	CastFleet(owner string, cast map[string]string, clear bool) error
	FixFleet(ctx context.Context, m FleetFix) (tab, pane string, err error)
}

var fleetReads = []string{"readFleet", "subscribeFleet", "unsubscribeFleet"}
var fleetWrites = []string{"fleetSet", "fleetChoose", "fleetCast", "fleetClear", "fleetFix"}

func (s *Server) fleet(c *conn, typ, id string, msg []byte) bool {
	if c.lines && slices.Contains(fleetWrites, typ) {
		if f, ok := s.Control.(fleetControl); ok {
			if typ == "fleetFix" {
				data, err := fixFleet(s.ctlOf(c).ctx, f, msg)
				c.reply(answer(id, data, err))
				return true
			}
			c.reply(answer(id, nil, s.changeFleet(f, typ, msg)))
			return true
		}
	}
	if s.Fleet == nil || !slices.Contains(fleetReads, typ) {
		return false
	}
	var r struct {
		envelope
		Session string `json:"session"`
	}
	if typ == "unsubscribeFleet" {
		var r envelope
		if err := decode(msg, &r); err != nil {
			c.reply(result(id, "invalid", err.Error()))
		} else {
			setFleetSubscription(c, s.ctlOf(c), nil)
			c.reply(result(id, "", ""))
		}
		return true
	}
	if err := decode(msg, &r); err != nil {
		c.reply(result(id, "invalid", err.Error()))
		return true
	}
	st := s.Fleet.FleetState()
	sess, err := pickSession(st, r.Session, control.Caller{})
	if err != nil && (r.Session != "" || typ == "subscribeFleet") {
		c.reply(answer(id, nil, err))
		return true
	}
	if typ == "readFleet" {
		c.reply(answer(id, fleetData(st, s.fleetSettings(), sess.ID), nil))
	} else {
		s.subscribeFleet(c, id, sess.ID)
	}
	return true
}

func (s *Server) changeFleet(f fleetControl, typ string, msg []byte) error {
	var r struct {
		envelope
		Session string            `json:"session"`
		Tab     string            `json:"tab"`
		Patch   *model.FleetPatch `json:"patch"`
		Cast    map[string]string `json:"cast"`
		Clear   bool              `json:"clear"`
	}
	if err := decode(msg, &r); err != nil {
		return ctlErr{"invalid", err.Error()}
	}
	if (r.Patch != nil) != (typ == "fleetSet") {
		return ctlErr{"invalid", "fleetSet requires a patch and only fleetSet accepts one"}
	}
	if (len(r.Cast) > 0 || r.Clear) && typ != "fleetCast" {
		return ctlErr{"invalid", "cast and clear are only accepted by fleetCast"}
	}
	if typ == "fleetCast" && r.Clear == (len(r.Cast) > 0) {
		return ctlErr{"invalid", "fleetCast requires either cast entries or clear: true"}
	}
	st := s.Control.State()
	if typ == "fleetChoose" {
		sess, err := pickSession(st, r.Session, control.Caller{})
		if err != nil {
			return err
		}
		owner := ""
		if r.Tab != "" {
			w, err := resolveTab(st, sess.ID, r.Tab)
			if err != nil {
				return err
			}
			owner = w.ID
		}
		return f.ChooseFleet(sess.ID, owner)
	}
	w, err := resolveFleetPlanTab(st, r.Session, r.Tab)
	if err != nil {
		return err
	}
	if w.Monitor {
		return ctlErr{"invalid", "a Monitor tab cannot own a fleet plan"}
	}
	if typ == "fleetSet" {
		settings := s.Control.Settings()
		for _, task := range r.Patch.Tasks {
			if _, ok := settings.FindPreset(task.Driver); task.Driver != "" && !ok {
				return ctlErr{"invalid", fmt.Sprintf("fleet task %q names unknown driver preset %q", task.ID, task.Driver)}
			}
			if _, ok := settings.Fleet.Lane(task.Lane); task.Lane != "" && !ok {
				return ctlErr{"invalid", fmt.Sprintf("fleet task %q names unavailable lane %q", task.ID, task.Lane)}
			}
		}
		return f.PatchFleet(w.ID, *r.Patch)
	}
	if typ == "fleetCast" {
		return f.CastFleet(w.ID, r.Cast, r.Clear)
	}
	f.ClearFleet(w.ID)
	return nil
}

func resolveFleetPlanTab(st model.State, session, addr string) (model.Workspace, error) {
	if id, exact := strings.CutPrefix(addr, "@"); exact && id != "" && st.Workspace(id) == nil {
		for _, c := range st.Closed {
			if c.Tab.ID == id {
				return c.Tab, nil
			}
		}
		if _, ok := st.Fleet[id]; ok {
			return model.Workspace{ID: id}, nil
		}
	}
	return resolveTab(st, session, addr)
}

func (s *Server) fleetSettings() config.Settings {
	if sr, ok := s.Fleet.(interface{ Settings() config.Settings }); ok {
		return sr.Settings()
	}
	if s.Control != nil {
		return s.Control.Settings()
	}
	return config.Settings{}
}

func fleetData(st model.State, settings config.Settings, session string) map[string]any {
	v := fleet.SnapshotOfAtSettings(st, session, time.Now(), settings)
	return map[string]any{"session": v.Session, "owner": v.Owner, "plans": v.Plans, "graph": v.Graph}
}

// The reader goroutine replaces or stops subscriptions. Cancel before
// removing a queued push so that the old subscription cannot queue it again.
func setFleetSubscription(c *conn, x *ctl, stop context.CancelFunc) {
	if x.stopFleet != nil {
		x.stopFleet()
		c.mu.Lock()
		c.dropControl("fleet")
		c.mu.Unlock()
	}
	x.stopFleet = stop
}

func (s *Server) subscribeFleet(c *conn, id, session string) {
	x := s.ctlOf(c)
	ctx, stop := context.WithCancel(x.ctx)
	setFleetSubscription(c, x, stop)
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	unwatch := s.Fleet.Watch(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}, func(string, int) {})
	c.reply(result(id, "", ""))
	go func() {
		defer unwatch()
		var last []byte
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
			data := fleetData(s.Fleet.FleetState(), s.fleetSettings(), session)
			data["type"] = "fleet"
			frame := mustJSON(data)
			if bytes.Equal(frame, last) {
				continue
			}
			if c.lines && len(frame) > maxResultBytes {
				c.replyControl(ctx, result(id, "tooLarge", fmt.Sprintf("the fleet frame is %d bytes, over the socket's %d", len(frame), maxResultBytes)))
				return
			}
			if !c.queueControl(ctx, frame, "fleet") {
				return
			}
			last = frame
		}
	}()
}
