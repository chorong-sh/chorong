package decide

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// A rich body is an optional A2UI (a2ui.org, v1.0 basic catalog) component
// list on an item or message: {"components": [{"id", "component", ...}]},
// flat, children referenced by id, one component with id "root". The
// question or message text stays the plain fallback every client shows.
// Values are literals only: decide has no data model to bind to.
const (
	MaxUIBytes      = 32 << 10
	MaxUIComponents = 200
	MaxUIDepth      = 8

	// Table and Chart bounds, so one body cannot hold a whole export.
	MaxUITableColumns = 12
	MaxUITableRows    = 100
	MaxUIChartPoints  = 500
	MaxUIBarChartBars = 100

	// MaxUITabs bounds a Tabs component's tabs.
	MaxUITabs = 12
)

// UIComponents lists the components a body may use, in the order errors
// name them.
// Table and Chart are decide extensions: the dashboard panel kinds of the
// same names, as components. BarChart, Badge, PullRequest, Code and Details
// are decide extensions too.
// Other A2UI renderers show them as unknown, so the plain text must carry
// their content.
var UIComponents = []string{
	"Text", "Column", "Row", "List", "Card", "Divider", "Image", "Tabs", "Table", "Chart", "BarChart", "Badge", "PullRequest", "Code", "Details",
	"CheckBox", "ChoicePicker", "TextField", "DateTimeInput", "Slider",
}

var (
	// h1, h2 and h3 are a decide extension to the basic catalog's Text
	// variants; other A2UI renderers treat an unknown variant as body.
	uiTextVariants   = []string{"body", "caption", "h1", "h2", "h3"}
	uiListDirections = []string{"vertical", "horizontal"}
	uiDividerAxes    = []string{"horizontal", "vertical"}
	uiCodeVariants   = []string{"plain", "diff"}
	// uiStates color a Badge or a Table cell, like a panel List row's state
	// plus a neutral info.
	uiStates = []string{"ok", "warn", "fail", "info"}
	// A PullRequest's states, as a forge reports them.
	uiPRStates  = []string{"open", "draft", "merged", "closed"}
	uiPRChecks  = []string{"pass", "pending", "fail"}
	uiPRReviews = []string{"approved", "changes", "pending"}
)

// uiNode is one component with the properties decide reads. Other
// properties (justify, align, @accessibility, ...) are kept but not checked.
type uiNode struct {
	ID        *string         `json:"id"`
	Component *string         `json:"component"`
	Text      json.RawMessage `json:"text"`
	Variant   json.RawMessage `json:"variant"`
	Children  json.RawMessage `json:"children"`
	Child     json.RawMessage `json:"child"`
	Direction json.RawMessage `json:"direction"`
	Axis      json.RawMessage `json:"axis"`
	URL       json.RawMessage `json:"url"`
	Tabs      json.RawMessage `json:"tabs"`
	State     json.RawMessage `json:"state"`
}

// ValidateUI checks a rich body. Empty means no body. Errors say what was
// expected and what was found.
func ValidateUI(raw json.RawMessage) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := validateUI(raw); err != nil {
		return fmt.Errorf("decide ui: %w", err)
	}
	return nil
}

func validateUI(raw json.RawMessage) error {
	if len(raw) > MaxUIBytes {
		return fmt.Errorf("body is %d bytes, want at most %d bytes", len(raw), MaxUIBytes)
	}
	if !json.Valid(raw) {
		return fmt.Errorf("body is not valid JSON")
	}
	var body struct {
		Components *[]json.RawMessage `json:"components"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || bytes.TrimSpace(raw)[0] != '{' {
		return fmt.Errorf(`want an object {"components": [...]}, found %s`, jsonKind(raw))
	}
	if body.Components == nil {
		return fmt.Errorf(`missing "components": want {"components": [{"id": "root", ...}]}`)
	}
	comps := *body.Components
	if len(comps) > MaxUIComponents {
		return fmt.Errorf("%d components, want at most %d components", len(comps), MaxUIComponents)
	}
	nodes := map[string]uiNode{}
	order := []string{}
	for i, c := range comps {
		var n uiNode
		if err := json.Unmarshal(c, &n); err != nil {
			return fmt.Errorf("components[%d]: want an object, found %s", i, jsonKind(c))
		}
		if n.ID == nil || *n.ID == "" {
			return fmt.Errorf(`components[%d]: missing "id" (a non-empty string)`, i)
		}
		where := fmt.Sprintf("components[%d] (id %q)", i, *n.ID)
		if _, dup := nodes[*n.ID]; dup {
			return fmt.Errorf("%s: duplicate id %q", where, *n.ID)
		}
		if err := checkUINode(n, c); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		nodes[*n.ID] = n
		order = append(order, *n.ID)
	}
	if _, ok := nodes["root"]; !ok {
		return fmt.Errorf(`no component with id "root"; want one as the top of the body`)
	}
	parent := map[string]string{}
	seen := map[string]bool{"root": true}
	var walk func(id string, depth int) error
	walk = func(id string, depth int) error {
		if depth > MaxUIDepth {
			return fmt.Errorf("nesting depth exceeds %d at %q", MaxUIDepth, id)
		}
		for _, kid := range uiKids(nodes[id]) {
			if _, ok := nodes[kid]; !ok {
				return fmt.Errorf("component %q refers to child %q, which does not exist", id, kid)
			}
			if kid == "root" {
				return fmt.Errorf("component %q lists %q as a child: the children form a loop", id, "root")
			}
			if p, ok := parent[kid]; ok {
				return fmt.Errorf("component %q has more than one parent (%q and %q)", kid, p, id)
			}
			parent[kid] = id
			seen[kid] = true
			if err := walk(kid, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("root", 1); err != nil {
		return err
	}
	for _, id := range order {
		if !seen[id] {
			return fmt.Errorf("component %q is not reachable from %q", id, "root")
		}
	}
	return nil
}

func checkUINode(n uiNode, raw json.RawMessage) error {
	if n.Component == nil {
		return fmt.Errorf(`missing "component"; want one of %s`, strings.Join(UIComponents, ", "))
	}
	switch *n.Component {
	case "Text":
		if _, err := uiString(n.Text, "text", true); err != nil {
			return err
		}
		return uiEnum(n.Variant, "variant", uiTextVariants)
	case "Column", "Row":
		_, err := uiIDs(n.Children)
		return err
	case "List":
		if _, err := uiIDs(n.Children); err != nil {
			return err
		}
		return uiEnum(n.Direction, "direction", uiListDirections)
	case "Card":
		_, err := uiString(n.Child, "child", true)
		return err
	case "Divider":
		return uiEnum(n.Axis, "axis", uiDividerAxes)
	case "Image":
		u, err := uiString(n.URL, "url", true)
		if err != nil {
			return err
		}
		return checkUIImageURL(u)
	case "Tabs":
		_, err := uiTabs(n.Tabs)
		return err
	case "Table":
		return checkUITable(raw)
	case "Chart":
		return checkUIChart(raw)
	case "Badge":
		if _, err := uiString(n.Text, "text", true); err != nil {
			return err
		}
		return uiEnum(n.State, "state", uiStates)
	case "Details":
		return checkUIDetails(n, raw)
	case "Code":
		if _, err := uiString(n.Text, "text", true); err != nil {
			return err
		}
		return uiEnum(n.Variant, "variant", uiCodeVariants)
	case "PullRequest":
		return checkUIPullRequest(raw)
	case "BarChart":
		if err := checkUIBarChart(raw); err != nil {
			return fmt.Errorf("bar chart: %w", err)
		}
		return nil
	case "CheckBox", "ChoicePicker", "TextField", "DateTimeInput", "Slider":
		return checkUIInput(raw)
	}
	return fmt.Errorf("unknown component %q; want one of %s", *n.Component, strings.Join(UIComponents, ", "))
}

// checkUITable runs the Table panel validator, then the body's bounds and
// one cell per column in every row. A body cell may also be a
// {"text", "state"} object, a decide extension; the panel validator sees
// its text.
func checkUITable(raw json.RawMessage) error {
	raw, err := uiTableScalars(raw)
	if err != nil {
		return fmt.Errorf("table: %w", err)
	}
	if err := validatePanelTable(raw); err != nil {
		return fmt.Errorf("table: %w", err)
	}
	var t PanelTableData
	if err := json.Unmarshal(raw, &t); err != nil {
		return fmt.Errorf("table: %w", err)
	}
	if n := len(t.Columns); n < 1 || n > MaxUITableColumns {
		return fmt.Errorf("table: %d columns, want at least 1 and at most %d", n, MaxUITableColumns)
	}
	if n := len(t.Rows); n > MaxUITableRows {
		return fmt.Errorf("table: %d rows, want at most %d", n, MaxUITableRows)
	}
	for i, row := range t.Rows {
		if len(row) != len(t.Columns) {
			return fmt.Errorf("table: rows[%d] has %d cells, want %d (one per column)", i, len(row), len(t.Columns))
		}
	}
	return nil
}

// checkUIDetails checks a collapsible: a summary line that opens one child.
func checkUIDetails(n uiNode, raw json.RawMessage) error {
	var d struct{ Summary, Open json.RawMessage }
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	if _, err := uiString(d.Summary, "summary", true); err != nil {
		return err
	}
	if len(d.Open) > 0 && jsonKind(d.Open) != "a boolean" {
		return fmt.Errorf(`"open" must be a boolean, found %s`, jsonKind(d.Open))
	}
	_, err := uiString(n.Child, "child", true)
	return err
}

// checkUIPullRequest checks a PR chip: a link with a title and optional
// state, checks, review and note, all literals the author read off the forge.
func checkUIPullRequest(raw json.RawMessage) error {
	var pr struct {
		URL, Title, State, Checks, Review, Note json.RawMessage
	}
	if err := json.Unmarshal(raw, &pr); err != nil {
		return err
	}
	u, err := uiString(pr.URL, "url", true)
	if err != nil {
		return err
	}
	if !httpURL(u) {
		return fmt.Errorf(`"url" must be an absolute http or https link, found %q`, u)
	}
	if _, err := uiString(pr.Title, "title", true); err != nil {
		return err
	}
	if _, err := uiString(pr.Note, "note", false); err != nil {
		return err
	}
	for _, e := range []struct {
		raw     json.RawMessage
		field   string
		allowed []string
	}{{pr.State, "state", uiPRStates}, {pr.Checks, "checks", uiPRChecks}, {pr.Review, "review", uiPRReviews}} {
		if err := uiEnum(e.raw, e.field, e.allowed); err != nil {
			return err
		}
	}
	return nil
}

// uiTableScalars checks each {"text", "state"} cell and swaps it for its
// text. Anything else is left for validatePanelTable to judge.
func uiTableScalars(raw json.RawMessage) (json.RawMessage, error) {
	var t map[string]json.RawMessage
	var rows [][]json.RawMessage
	if json.Unmarshal(raw, &t) != nil || json.Unmarshal(t["rows"], &rows) != nil {
		return raw, nil
	}
	for i, row := range rows {
		for j, c := range row {
			var cell struct {
				Text  json.RawMessage `json:"text"`
				State json.RawMessage `json:"state"`
			}
			if jsonKind(c) != "an object" || json.Unmarshal(c, &cell) != nil || len(cell.Text) == 0 {
				continue
			}
			if k := jsonKind(cell.Text); k == "an object" || k == "a list" {
				return nil, fmt.Errorf(`rows[%d][%d]: "text" must be a scalar value, found %s`, i, j, k)
			}
			if err := uiEnum(cell.State, "state", uiStates); err != nil {
				return nil, fmt.Errorf("rows[%d][%d]: %w", i, j, err)
			}
			rows[i][j] = cell.Text
		}
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	t["rows"] = b
	return json.Marshal(t)
}

// checkUIChart runs the Chart panel validator, then the body's bounds.
func checkUIChart(raw json.RawMessage) error {
	if err := validatePanelChart(raw); err != nil {
		return fmt.Errorf("chart: %w", err)
	}
	var c PanelChartData
	if err := json.Unmarshal(raw, &c); err != nil {
		return fmt.Errorf("chart: %w", err)
	}
	if n := len(c.Series); n < 1 || n > MaxUIChartPoints {
		return fmt.Errorf("chart: %d points in \"series\", want at least 1 and at most %d", n, MaxUIChartPoints)
	}
	if n := len(c.Plan); n > MaxUIChartPoints {
		return fmt.Errorf("chart: %d points in \"plan\", want at most %d", n, MaxUIChartPoints)
	}
	return nil
}

// checkUIBarChart checks a BarChart: 1 to MaxUIBarChartBars bars, each a
// labelled value from 0 up to its max, the bar's own or the chart's. A value
// above its max is an error rather than a full bar, so a bar never hides
// how far over it is.
func checkUIBarChart(raw json.RawMessage) error {
	var c struct {
		Bars json.RawMessage `json:"bars"`
		Max  json.RawMessage `json:"max"`
		Unit json.RawMessage `json:"unit"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return err
	}
	if _, err := uiString(c.Unit, "unit", false); err != nil {
		return err
	}
	chartMax, err := uiBarMax(c.Max)
	if err != nil {
		return err
	}
	if len(c.Bars) == 0 {
		return errors.New(`missing "bars" (a list of {"label", "value", "max", "note"})`)
	}
	var bars []json.RawMessage
	if err := json.Unmarshal(c.Bars, &bars); err != nil {
		return fmt.Errorf(`"bars" must be a list of {"label", "value"}, found %s`, jsonKind(c.Bars))
	}
	if n := len(bars); n < 1 || n > MaxUIBarChartBars {
		return fmt.Errorf(`%d "bars", want at least 1 and at most %d`, n, MaxUIBarChartBars)
	}
	for i, b := range bars {
		if err := checkUIBar(b, chartMax); err != nil {
			return fmt.Errorf("bars[%d]: %w", i, err)
		}
	}
	return nil
}

func checkUIBar(raw json.RawMessage, chartMax *float64) error {
	var b struct {
		Label json.RawMessage `json:"label"`
		Value json.RawMessage `json:"value"`
		Max   json.RawMessage `json:"max"`
		Note  json.RawMessage `json:"note"`
	}
	if err := json.Unmarshal(raw, &b); err != nil || jsonKind(raw) != "an object" {
		return fmt.Errorf(`want an object {"label", "value"}, found %s`, jsonKind(raw))
	}
	if _, err := uiString(b.Label, "label", true); err != nil {
		return err
	}
	if _, err := uiString(b.Note, "note", false); err != nil {
		return err
	}
	if len(b.Value) == 0 {
		return errors.New(`missing "value" (a number from 0 to "max")`)
	}
	value, err := uiAmount(b.Value, "value")
	if err != nil {
		return err
	}
	limit := chartMax
	if len(b.Max) > 0 {
		if limit, err = uiBarMax(b.Max); err != nil {
			return err
		}
	}
	if limit == nil {
		return errors.New(`no "max": set it on the bar or on the chart`)
	}
	if value > *limit {
		return fmt.Errorf(`"value" %v is above "max" %v`, value, *limit)
	}
	return nil
}

// uiBarMax reads an optional "max": nil when absent, else a number above 0.
func uiBarMax(raw json.RawMessage) (*float64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, err := uiAmount(raw, "max")
	if err != nil {
		return nil, err
	}
	if v == 0 {
		return nil, errors.New(`"max" must be above 0`)
	}
	return &v, nil
}

// uiAmount reads a finite number of at least 0. Unlike uiNumber, null and
// an out-of-range literal are errors, not 0.
func uiAmount(raw json.RawMessage, field string) (float64, error) {
	if k := jsonKind(raw); k != "a number" {
		return 0, fmt.Errorf("%q must be a number, found %s", field, k)
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, fmt.Errorf("%q must be a finite number, found %s", field, bytes.TrimSpace(raw))
	}
	if v < 0 {
		return 0, fmt.Errorf("%q is %v, want at least 0", field, v)
	}
	return v, nil
}

// uiKids lists the ids a component points at, in order.
func uiKids(n uiNode) []string {
	if *n.Component == "Card" || *n.Component == "Details" {
		s, _ := uiString(n.Child, "child", true)
		return []string{s}
	}
	if *n.Component == "Tabs" {
		ids, _ := uiTabs(n.Tabs)
		return ids
	}
	ids, _ := uiIDs(n.Children)
	return ids
}

// uiTabs checks a Tabs component's "tabs" and returns each tab's child id.
func uiTabs(raw json.RawMessage) ([]string, error) {
	var tabs []struct {
		Title json.RawMessage `json:"title"`
		Child json.RawMessage `json:"child"`
	}
	if len(raw) == 0 {
		return nil, errors.New(`missing "tabs" (a list of {"title", "child"})`)
	}
	if err := json.Unmarshal(raw, &tabs); err != nil {
		return nil, fmt.Errorf(`"tabs" must be a list of {"title", "child"}, found %s`, jsonKind(raw))
	}
	if len(tabs) < 1 || len(tabs) > MaxUITabs {
		return nil, fmt.Errorf(`%d "tabs", want at least 1 and at most %d`, len(tabs), MaxUITabs)
	}
	ids := make([]string, 0, len(tabs))
	for i, tab := range tabs {
		if _, err := uiString(tab.Title, "title", true); err != nil {
			return nil, fmt.Errorf("tabs[%d]: %w", i, err)
		}
		id, err := uiString(tab.Child, "child", true)
		if err != nil {
			return nil, fmt.Errorf("tabs[%d]: %w", i, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func uiString(raw json.RawMessage, field string, required bool) (string, error) {
	if len(raw) == 0 {
		if required {
			return "", fmt.Errorf("missing %q (a string)", field)
		}
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("%q must be a literal string, found %s (data bindings are not supported)", field, jsonKind(raw))
	}
	return s, nil
}

func uiIDs(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, fmt.Errorf(`"children" must be a list of component ids, found %s (templates are not supported)`, jsonKind(raw))
	}
	return ids, nil
}

func uiEnum(raw json.RawMessage, field string, allowed []string) error {
	s, err := uiString(raw, field, false)
	if err != nil || s == "" {
		return err
	}
	for _, a := range allowed {
		if s == a {
			return nil
		}
	}
	return fmt.Errorf("%q is %q, want one of %s", field, s, strings.Join(allowed, ", "))
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// jsonKind names a JSON value's type for error messages.
func jsonKind(raw json.RawMessage) string {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return "nothing"
	}
	switch t[0] {
	case '{':
		return "an object"
	case '[':
		return "a list"
	case '"':
		return "a string"
	case 't', 'f':
		return "a boolean"
	case 'n':
		return "null"
	}
	return "a number"
}

// compactUI stores a body without insignificant whitespace.
func compactUI(raw json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return raw
	}
	return b.Bytes()
}
