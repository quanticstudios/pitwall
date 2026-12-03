package fleet

import (
	"encoding/json"
	"testing"
)

func TestFleetRingCycles(t *testing.T) {
	a, b, c := &Ring{Branch: "a"}, &Ring{Branch: "b"}, &Ring{Branch: "c"}
	a.Under, b.Under, c.Under = b, c, b
	seen := make(map[*Ring]bool)
	cutRingCycle(a, seen)
	cutRingCycle(b, seen)
	if a.Under != b || b.Under != c || c.Under != nil {
		t.Fatal("expected only the cyclic base link to be removed")
	}
	if _, err := json.Marshal(a); err != nil {
		t.Fatal(err)
	}
}
