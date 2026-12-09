package decide

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// FlattenUI turns a body written as a tree into the flat list ValidateUI
// and every renderer read. A body may be one root component, and a
// "children" entry, a "child" or a tab's "child" may be the component itself
// instead of its id. Nested components without an id get one. A body with
// nothing nested comes back unchanged; one that is not JSON is left for
// ValidateUI to report.
func FlattenUI(raw json.RawMessage) (json.RawMessage, error) {
	var top any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if len(bytes.TrimSpace(raw)) == 0 || dec.Decode(&top) != nil {
		return raw, nil
	}
	obj, ok := top.(map[string]any)
	if !ok {
		return raw, nil
	}
	list, hasList := obj["components"].([]any)
	if !hasList {
		if _, isComp := obj["component"]; !isComp {
			return raw, nil
		}
		if _, hasID := obj["id"]; !hasID {
			obj["id"] = "root"
		}
		list = []any{obj}
	}
	f := &uiFlattener{taken: map[string]bool{}}
	for _, c := range list {
		f.collectIDs(c)
	}
	nested := !hasList
	for _, c := range list {
		f.add(c, &nested)
	}
	if !nested {
		return raw, nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]any{"components": f.out}); err != nil {
		return nil, fmt.Errorf("decide ui: %w", err)
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

type uiFlattener struct {
	taken map[string]bool
	next  int
	out   []any
}

// collectIDs records every id written anywhere, so generated ones never
// collide with them.
func (f *uiFlattener) collectIDs(v any) {
	switch t := v.(type) {
	case map[string]any:
		if id, ok := t["id"].(string); ok {
			f.taken[id] = true
		}
		for _, x := range t {
			f.collectIDs(x)
		}
	case []any:
		for _, x := range t {
			f.collectIDs(x)
		}
	}
}

// add appends c, then the components nested in it, replacing each nested
// one with its id.
func (f *uiFlattener) add(c any, nested *bool) {
	f.out = append(f.out, c)
	m, ok := c.(map[string]any)
	if !ok {
		return
	}
	inline := func(v any) any {
		kid, ok := v.(map[string]any)
		if !ok {
			return v
		}
		*nested = true
		if _, hasID := kid["id"]; !hasID {
			kid["id"] = f.newID()
		}
		f.add(kid, nested)
		return kid["id"]
	}
	if kids, ok := m["children"].([]any); ok {
		for i := range kids {
			kids[i] = inline(kids[i])
		}
	}
	if _, ok := m["child"]; ok {
		m["child"] = inline(m["child"])
	}
	if tabs, ok := m["tabs"].([]any); ok {
		for _, tab := range tabs {
			if t, ok := tab.(map[string]any); ok {
				if _, ok := t["child"]; ok {
					t["child"] = inline(t["child"])
				}
			}
		}
	}
}

func (f *uiFlattener) newID() string {
	for {
		f.next++
		id := fmt.Sprintf("_%d", f.next)
		if !f.taken[id] {
			f.taken[id] = true
			return id
		}
	}
}
