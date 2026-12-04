// This client uses the fields and gob names in v0.3.26's wire.txt.
// Run it separately so current gob registrations cannot decode old replies.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"
)

const version, level = 18, 113

type envelope struct{ M any }
type hello struct {
	Version, Level     int
	Kind, Cwd, Session string
}
type syncRequest struct{}
type view struct{ Panes, Live []string }
type refusal struct{ Message string }

type node struct {
	Pane     string
	Children []*node
}

type stateMsg struct {
	State struct {
		Sessions   []struct{ ID, Name string }
		Workspaces []struct {
			ID, Name, ActiveTab string
			Lane                struct {
				Name   string
				Start  time.Time
				Nudged bool
			}
			Tabs []struct {
				ID     string
				Layout *node
			}
		}
		Panes []struct {
			ID, WorkspaceID string
			Exited          bool
		}
		PRs map[string]struct {
			Number      int
			State, Head string
		}
	}
}

type frame struct {
	Pane string
	Grid struct{ Cells []struct{ Content string } }
}

func init() {
	for name, shape := range map[string]any{
		"Hello": hello{}, "Sync": syncRequest{}, "View": view{},
		"StateMsg": stateMsg{}, "Frame": frame{}, "Error": refusal{},
	} {
		gob.RegisterName("github.com/quanticstudios/pitwall/internal/proto."+name, shape)
	}
}

func main() {
	for _, kind := range []string{"gui", "cli"} {
		if err := check(os.Args[1], os.Args[2], kind); err != nil {
			log.Fatalf("v0.3.26 %s: %v", kind, err)
		}
	}
}

func check(path, cwd, kind string) error {
	c, err := net.Dial("unix", path)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	var out bytes.Buffer
	enc := gob.NewEncoder(&out)
	send := func(m any) error {
		out.Reset()
		out.Write(make([]byte, 4))
		if err := enc.Encode(envelope{m}); err != nil {
			return err
		}
		binary.BigEndian.PutUint32(out.Bytes()[:4], uint32(out.Len()-4))
		_, err := out.WriteTo(c)
		return err
	}
	if err := send(hello{Version: version, Level: level, Kind: kind, Cwd: cwd}); err != nil {
		return err
	}
	var request any = syncRequest{}
	if kind == "gui" {
		request = view{Panes: []string{"pane"}, Live: []string{"pane"}}
	}
	if err := send(request); err != nil {
		return err
	}
	var in bytes.Reader
	dec := gob.NewDecoder(&in)
	for stateOK, ready := false, kind == "cli"; !stateOK || !ready; {
		var size uint32
		if err := binary.Read(c, binary.BigEndian, &size); err != nil {
			return fmt.Errorf("waiting for restored state or frame: %w", err)
		}
		if size > 64<<20 {
			return fmt.Errorf("oversized frame: %d", size)
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(c, body); err != nil {
			return err
		}
		in.Reset(body)
		var e envelope
		if err := dec.Decode(&e); err != nil {
			return err
		}
		switch msg := e.M.(type) {
		case refusal:
			return fmt.Errorf("daemon replied: %s", msg.Message)
		case stateMsg:
			if err := msg.check(); err != nil {
				return err
			}
			stateOK = true
		case frame:
			var text strings.Builder
			for _, cell := range msg.Grid.Cells {
				text.WriteString(cell.Content)
			}
			ready = ready || msg.Pane == "pane" && strings.Contains(text.String(), "fake-claude ready")
		}
	}
	return nil
}

func (m stateMsg) check() error {
	s := m.State
	if len(s.Sessions) != 1 || s.Sessions[0].ID != "session" || s.Sessions[0].Name != "work" {
		return fmt.Errorf("restored sessions: %+v", s.Sessions)
	}
	if len(s.Workspaces) != 1 || len(s.Panes) != 1 {
		return fmt.Errorf("restored %d workspaces and %d panes", len(s.Workspaces), len(s.Panes))
	}
	w, p := s.Workspaces[0], s.Panes[0]
	if w.ID != "worker" || w.Name != "work" || w.ActiveTab != "tab" || len(w.Tabs) != 1 || w.Tabs[0].ID != "tab" ||
		w.Lane.Name != "small" || !w.Lane.Nudged || !w.Lane.Start.Equal(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)) {
		return fmt.Errorf("restored workspace: %+v", w)
	}
	n := w.Tabs[0].Layout
	if n == nil || n.Pane != "pane" || len(n.Children) != 0 || p.ID != n.Pane || p.WorkspaceID != w.ID || p.Exited {
		return fmt.Errorf("restored layout %+v and pane %+v", n, p)
	}
	if pr := s.PRs[w.ID]; pr.Number != 4 || pr.State != "open" || pr.Head != "abc" {
		return fmt.Errorf("restored PR: %+v", pr)
	}
	return nil
}
