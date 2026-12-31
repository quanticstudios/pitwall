package acp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// RegistryURL is the public list of ACP agents.
const RegistryURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

const (
	maxRegistryBytes  = 1 << 20
	maxRegistryAgents = 500
	registryAge       = 5 * time.Minute // its own Cache-Control
	registryTimeout   = 15 * time.Second
)

// RegistryAgent is one agent of the registry, for a person to read. The
// text is its publisher's.
type RegistryAgent struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	License     string            `json:"license,omitempty"`
	Website     string            `json:"website,omitempty"`
	Repository  string            `json:"repository,omitempty"`
	Installs    []RegistryInstall `json:"installs"`
}

// RegistryInstall is a way the publisher offers the agent. pitwall runs
// none of them.
type RegistryInstall struct {
	Kind    string `json:"kind"`              // npx, uvx, binary
	Package string `json:"package,omitempty"` // npx and uvx
}

// Registry reads RegistryURL when asked and keeps the answer for a while.
type Registry struct {
	URL    string // RegistryURL when empty
	Client *http.Client

	mu   sync.Mutex
	at   time.Time
	list []RegistryAgent
}

// List is the registry's agents by name, and when it was fetched. A fetch
// that fails answers its error, never an older list as if it were new.
func (r *Registry) List(ctx context.Context) ([]RegistryAgent, time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.at) < registryAge {
		return r.list, r.at, nil
	}
	ctx, cancel := context.WithTimeout(ctx, registryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cmp.Or(r.URL, RegistryURL), nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	req.Header.Set("User-Agent", "pitwall")
	c := http.Client{}
	if r.Client != nil {
		c = *r.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("could not reach the ACP registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("the ACP registry answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryBytes+1))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("could not read the ACP registry: %w", err)
	}
	if len(b) > maxRegistryBytes {
		return nil, time.Time{}, errors.New("the ACP registry is over 1 MiB")
	}
	list, err := parseRegistry(b)
	if err != nil {
		return nil, time.Time{}, err
	}
	r.list, r.at = list, time.Now()
	return r.list, r.at, nil
}

var registryID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// parseRegistry leaves out an entry that does not decode, has no usable id
// or name, or repeats an id, so one bad entry does not hide the rest.
func parseRegistry(b []byte) ([]RegistryAgent, error) {
	var doc struct {
		Agents []json.RawMessage `json:"agents"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Agents == nil {
		return nil, errors.New("the ACP registry is not in a format pitwall reads")
	}
	out, seen := []RegistryAgent{}, map[string]bool{}
	for _, raw := range doc.Agents {
		var a struct {
			ID, Name, Version, Description, License, Website, Repository string
			Distribution                                                 map[string]json.RawMessage
		}
		if json.Unmarshal(raw, &a) != nil || !registryID.MatchString(a.ID) || seen[a.ID] || len(out) == maxRegistryAgents {
			continue
		}
		v := RegistryAgent{ID: a.ID, Name: oneLine(a.Name, 160), Version: oneLine(a.Version, 128), Description: oneLine(a.Description, 1024),
			License: oneLine(a.License, 128), Website: httpsLink(a.Website), Repository: httpsLink(a.Repository), Installs: []RegistryInstall{}}
		if v.Name == "" {
			continue
		}
		for _, kind := range []string{"npx", "uvx", "binary"} {
			d, ok := a.Distribution[kind]
			if !ok {
				continue
			}
			var p struct{ Package string }
			if kind != "binary" {
				json.Unmarshal(d, &p) // a malformed package only goes unnamed
			}
			v.Installs = append(v.Installs, RegistryInstall{kind, oneLine(p.Package, 256)})
		}
		seen[a.ID] = true
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b RegistryAgent) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

// oneLine is s without control and format characters, such as the ones
// that turn text around, and cut to n runes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func httpsLink(s string) string {
	u, err := url.Parse(s)
	if err != nil || len(s) > 2048 || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}
