package session

import (
	"reflect"
	"slices"
	"testing"
)

// TestSameItemFields: sameItem compares every field of Item. A new field
// fails here until sameItem compares it too.
func TestSameItemFields(t *testing.T) {
	var got []string
	for f := range reflect.TypeFor[Item]().Fields() {
		got = append(got, f.Name)
	}
	want := []string{"Attachments", "CreatedAt", "ID", "Kind", "Phase", "Model", "Provider", "Text", "Tool", "TurnID", "UpdatedAt", "Cut"}
	if !slices.Equal(got, want) {
		t.Fatalf("Item fields %v, sameItem compares %v", got, want)
	}
	it := Item{ID: "a", Text: "x", Tool: &ToolCall{CallID: "c"}, Attachments: []Attachment{{ID: "i"}}}
	if !sameItem(it, it) {
		t.Fatal("an item is not the same as itself")
	}
	for _, change := range []func(*Item){
		func(i *Item) { i.Text += "y" },
		func(i *Item) { i.Tool = &ToolCall{CallID: "c"} }, // equal, but not the same pointer
		func(i *Item) { i.Attachments = slices.Clone(i.Attachments) },
		func(i *Item) { i.Attachments = nil },
		func(i *Item) { i.Cut = true },
	} {
		q := it
		change(&q)
		if sameItem(it, q) {
			t.Errorf("sameItem(%+v, %+v)", it, q)
		}
	}
	if sameItem(Item{}, Item{Attachments: []Attachment{}}) {
		t.Error("nil and empty attachments differ to reflect.DeepEqual")
	}
}
