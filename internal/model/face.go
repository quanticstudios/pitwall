package model

// AgentFace is the visual identity of a named agent role. Avatar is an
// opaque content hash of the portrait bytes, never a filesystem path.
type AgentFace struct {
	Name   string `json:"name,omitempty"`
	Title  string `json:"title,omitempty"`
	Color  string `json:"color,omitempty"`
	Glyph  string `json:"glyph,omitempty"`
	Avatar string `json:"avatar,omitempty"`
}
