//go:build !nogui

package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/app"
)

// A secret goes to the host that owns its chat and its answer comes from
// there. The backend keeps no copy among the requests it waits on, and an
// older daemon's refusal does not name the value.
func TestSecretSaveRoute(t *testing.T) {
	value := "v4lue-" + strings.Repeat("aB3", 8)
	at := func(level int) *backend {
		return &backend{link: app.Link{Level: level}, chatReq: map[string][]any{}, outWake: make(chan struct{}, 1)}
	}
	here, box := at(proto.Level), at(proto.Level)
	hosts := []*hostLink{{b: here}, {b: box}}
	m := &multi{hosts: hosts, cur: hosts[0], owner: map[string]*hostLink{"c1": hosts[0], "c2": hosts[1]}}
	save := proto.SecretSave{Chat: "c2", ID: "s1", Value: value}
	if err := m.Send(save); err != nil {
		t.Fatal(err)
	}
	if len(here.out) != 0 || len(box.out) != 1 || box.out[0] != any(save) {
		t.Fatalf("sent %d here and %d to box", len(here.out), len(box.out))
	}
	if len(box.chatReq) != 0 {
		t.Fatal("the backend keeps the request, and the value in it")
	}
	box.secrets = map[string][]proto.SecretSaved{"c2": {{Chat: "c2", ID: "s1", Path: "/on/box"}}}
	if got := m.SecretsSaved("c2"); len(got) != 1 || got[0].Path != "/on/box" || len(m.SecretsSaved("c2")) != 0 || len(m.SecretsSaved("c1")) != 0 {
		t.Fatalf("answers %+v", got)
	}

	old := at(proto.SecretLevel - 1)
	err := old.Send(save)
	if err == nil || strings.Contains(fmt.Sprintf("%+v", err), value) || len(old.out) != 0 {
		t.Fatalf("an older daemon: sent %d, error names the value: %v", len(old.out), err != nil && strings.Contains(err.Error(), value))
	}
}
