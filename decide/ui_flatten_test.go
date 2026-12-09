package decide

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFlattenUITurnsATreeIntoTheFlatList(t *testing.T) {
	tree := `{"component": "Column", "children": [
	  {"component": "Text", "text": "<b>a</b>", "variant": "h2"},
	  {"id": "_1", "component": "Card", "child": {"component": "Badge", "text": "ok", "state": "ok"}},
	  "kept",
	  {"component": "Tabs", "tabs": [{"title": "T", "child": {"component": "Code", "text": "x", "variant": "diff"}}]},
	  {"component": "BarChart", "bars": [{"label": "l", "value": 1.50, "max": 2}]}
	]}`
	got, err := FlattenUI(json.RawMessage(tree))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Components []map[string]any `json:"components"`
	}
	if err := json.Unmarshal(got, &body); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range body.Components {
		ids = append(ids, c["id"].(string))
	}
	if want := "root _2 _1 _3 _4 _5 _6"; strings.Join(ids, " ") != want {
		t.Errorf("ids = %v, want %s (pre-order, skipping the written _1)", ids, want)
	}
	root := body.Components[0]["children"].([]any)
	if len(root) != 5 || root[0] != "_2" || root[1] != "_1" || root[2] != "kept" || root[3] != "_4" {
		t.Errorf("root children = %v", root)
	}
	for _, want := range []string{`"text":"<b>a</b>"`, `"value":1.50`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("flattened body %s lost %s", got, want)
		}
	}
	kept := `{"id": "kept", "component": "Divider"}`
	whole, _ := FlattenUI(json.RawMessage(`{"components": [{` + strings.Replace(tree[1:len(tree)-1], `"component": "Column"`, `"id": "root", "component": "Column"`, 1) + `}, ` + kept + `]}`))
	if err := ValidateUI(whole); err != nil {
		t.Errorf("ValidateUI(flattened components list) = %v\n%s", err, whole)
	}
}

func TestFlattenUILeavesFlatAndBrokenBodiesAlone(t *testing.T) {
	for _, raw := range []string{
		``, `not json`, `[1]`, `{"x": 1}`,
		`{"components": [{"id": "root", "component": "Card", "child": "a"}, {"id": "a", "component": "Text", "text": "x"}]}`,
	} {
		got, err := FlattenUI(json.RawMessage(raw))
		if err != nil || string(got) != raw {
			t.Errorf("FlattenUI(%q) = %q, %v; want it unchanged", raw, got, err)
		}
	}
}
