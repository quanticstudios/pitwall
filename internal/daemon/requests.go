package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/web"
)

// What a chat's agent asks the person for with `pitwall request`
// (docs/web-protocol.md, Agent requests). A request lives as long as the
// connection that opened it. The answer goes to that connection; a secret
// is never in the chat's snapshot, a delta, a log line or an error.

// maxAsks is how many requests one chat may have open.
const maxAsks = 8

type agentAsk struct {
	chat    string
	agentID string               // the agent's own ID, only for its RequestAnswer
	req     session.AgentRequest // ID is the daemon's, so an answer never reaches a later request
	owner   *client
}

// webScopes is each scope granted in web.json and its token.
func (d *Daemon) webScopes() (map[string]string, error) {
	f, err := web.Read(d.o.WebPath)
	return f.Scopes, err
}

// openRequest is proto.OpenRequest from client c.
func (d *Daemon) openRequest(c *client, m proto.OpenRequest) error {
	if err := m.Request.Check(); err != nil {
		return err
	}
	if scopes, _ := d.webScopes(); scopes[web.RequestsScope] == "" {
		return errors.New("no client may answer an agent's request yet; the user can allow it with: pitwall web token --grant " + web.RequestsScope)
	}
	d.mu.Lock()
	ch, open := d.chats[m.Chat], 0
	for _, a := range d.asks {
		if a.chat != m.Chat {
			continue
		}
		open++
		if a.agentID == m.Request.ID {
			ch = nil
		}
	}
	if ch == nil || m.Request.ID == "" || open >= maxAsks {
		d.mu.Unlock()
		if ch != nil && open >= maxAsks {
			return fmt.Errorf("the chat has %d requests open already", open)
		}
		return errors.New("a request needs a managed chat and an id of its own; in a terminal pane ask in your reply, or with pitwall form")
	}
	agentID := m.Request.ID
	m.Request.ID, m.Request.CreatedAt = newID(), session.Stamp(time.Now())
	d.asks = append(d.asks, agentAsk{m.Chat, agentID, m.Request, c})
	d.mu.Unlock()
	d.syncAsks(ch)
	return nil
}

// syncAsks brings c's snapshot up to the requests it has open now, so the
// last of several calls leaves it right. Callers hold no lock.
func (d *Daemon) syncAsks(c *chat) {
	c.do(func() {
		d.mu.Lock()
		var now []session.AgentRequest
		for _, a := range d.asks {
			if a.chat == c.id {
				now = append(now, a.req)
			}
		}
		d.mu.Unlock()
		c.setAsks(now)
		d.chatChanged(c)
	})
}

func (c *chat) setAsks(now []session.AgentRequest) {
	if len(now) == len(c.snap.AgentRequests) && (len(now) == 0 || reflect.DeepEqual(now, c.snap.AgentRequests)) {
		return
	}
	dl := session.Delta{Type: session.DeltaSessionPatch, Unset: []string{"agentRequests"}}
	if len(now) > 0 {
		set, _ := json.Marshal(map[string]any{"agentRequests": now}) // why: strings only, never fails
		dl = session.Delta{Type: session.DeltaSessionPatch, Set: set}
	}
	c.commit([]session.Delta{dl}, session.Stamp(time.Now()))
}

// AnswerRequest gives the person's answer to the agent that waits for it.
func (h chatHub) AnswerRequest(sessionID, requestID string, a session.AgentAnswer) error {
	d := h.d
	d.mu.Lock()
	i := slices.IndexFunc(d.asks, func(x agentAsk) bool { return x.chat == sessionID && x.req.ID == requestID })
	ch := d.chats[sessionID]
	if i < 0 || ch == nil {
		d.mu.Unlock()
		return chatError{"not-found", "the agent no longer waits for this answer"}
	}
	ask := d.asks[i]
	if err := a.Check(ask.req.Kind); err != nil {
		d.mu.Unlock()
		return invalid("%v", err)
	}
	out := proto.RequestAnswer{ID: ask.agentID, Answer: a}
	if a.Secret != "" && ask.req.Delivery == "file" {
		path, err := writeSecret(secretsDir(sessionID), a.Secret)
		if err != nil {
			d.mu.Unlock()
			log.Printf("chat %s: save a secret: %v", sessionID, err)
			return errors.New("could not write the secret's file; the agent still waits")
		}
		out.Path, out.Answer.Secret = path, ""
		ask.owner.secrets = append(ask.owner.secrets, path)
	}
	d.asks = slices.Delete(d.asks, i, i+1)
	ask.owner.queue(out)
	d.mu.Unlock()
	d.syncAsks(ch)
	return nil
}

// dropAsks ends the requests client c opened, and the secret files it was
// given, as it disconnects.
func (d *Daemon) dropAsks(c *client) {
	d.mu.Lock()
	chats := map[*chat]bool{}
	d.asks = slices.DeleteFunc(d.asks, func(a agentAsk) bool {
		if a.owner == c && d.chats[a.chat] != nil {
			chats[d.chats[a.chat]] = true
		}
		return a.owner == c
	})
	paths := c.secrets
	c.secrets = nil
	d.mu.Unlock()
	for _, p := range paths {
		logExpiryError(os.Remove(p))
	}
	for ch := range chats {
		d.syncAsks(ch)
	}
}

// closeAsks tells whoever waits on chat id that it closed. Callers hold
// d.mu.
func (d *Daemon) closeAsks(id string) {
	d.asks = slices.DeleteFunc(d.asks, func(a agentAsk) bool {
		if a.chat == id {
			a.owner.queue(proto.RequestAnswer{ID: a.agentID, Closed: true})
		}
		return a.chat == id
	})
}
