package web

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/quanticstudios/pitwall/internal/proto"
)

// chatDeltas projects v0.5.0 snapshots and deltas. The log and subscribers
// using the current schema retain the original.
func (c *conn) chatDeltas(d proto.ChatDeltas) proto.ChatDeltas {
	if c.extendedChatFrames {
		return d
	}
	d.Snapshot = legacyChatJSON(d.Snapshot)
	copied := false
	for i, delta := range d.Deltas {
		legacy := legacyChatJSON(delta)
		if bytes.Equal(legacy, delta) {
			continue
		}
		if !copied {
			d.Deltas = slices.Clone(d.Deltas)
			copied = true
		}
		d.Deltas[i] = legacy
	}
	return d
}

func legacyChatJSON(data []byte) []byte {
	if !bytes.Contains(data, []byte(`"readOnly"`)) && !bytes.Contains(data, []byte(`"permission-approval"`)) && !bytes.Contains(data, []byte(`"mcp-elicitation"`)) &&
		!bytes.Contains(data, []byte(`"document"`)) && !bytes.Contains(data, []byte(`"uploaded"`)) && !bytes.Contains(data, []byte(`"image/gif"`)) {
		return data
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return data
	}
	if string(m["permissionMode"]) == `"readOnly"` {
		m["permissionMode"] = json.RawMessage(`"default"`)
	}
	switch string(m["requestType"]) {
	case `"permission-approval"`, `"mcp-elicitation"`:
		m["requestType"] = json.RawMessage(`"unknown"`)
	}
	for _, key := range []string{"snapshot", "set", "approval", "item", "patch"} {
		if raw, ok := m[key]; ok {
			m[key] = legacyChatJSON(raw)
		}
	}
	for _, key := range []string{"pendingApprovals", "content", "queuedInputs"} {
		var rows []json.RawMessage
		if raw, ok := m[key]; ok && json.Unmarshal(raw, &rows) == nil {
			for i, row := range rows {
				rows[i] = legacyChatJSON(row)
			}
			m[key] = mustJSON(rows)
		}
	}
	if raw, ok := m["attachments"]; ok {
		m["attachments"] = legacyAttachments(raw)
	}
	return mustJSON(m)
}

func legacyAttachments(raw json.RawMessage) json.RawMessage {
	var attachments []json.RawMessage
	if json.Unmarshal(raw, &attachments) != nil {
		return raw
	}
	attachments = slices.DeleteFunc(attachments, func(value json.RawMessage) bool {
		var a struct{ Kind, MimeType string }
		if json.Unmarshal(value, &a) != nil {
			return false
		}
		return a.Kind == "document" || a.Kind == "uploaded" || a.Kind == "image" && a.MimeType == "image/gif"
	})
	return mustJSON(attachments)
}
