package decide

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const uiExample = `{"components": [
  {"id": "root", "component": "Column", "children": ["head", "title", "card", "rule", "steps", "shot"]},
  {"id": "head", "component": "Text", "text": "Disk alert", "variant": "h2"},
  {"id": "title", "component": "Text", "text": "Disk alert on node-7", "variant": "body"},
  {"id": "card", "component": "Card", "child": "row"},
  {"id": "row", "component": "Row", "children": ["k", "v"], "justify": "spaceBetween"},
  {"id": "k", "component": "Text", "text": "Usage", "variant": "caption"},
  {"id": "v", "component": "Text", "text": "91%"},
  {"id": "rule", "component": "Divider"},
  {"id": "steps", "component": "List", "children": ["s1", "s2"], "direction": "vertical"},
  {"id": "s1", "component": "Text", "text": "Rotate logs"},
  {"id": "s2", "component": "Text", "text": "Re-run compaction"},
  {"id": "shot", "component": "Image", "url": "https://example.com/disk.png", "description": "disk graph"}
]}`

func TestValidateUIAcceptsTheBasicSubset(t *testing.T) {
	if err := ValidateUI(json.RawMessage(uiExample)); err != nil {
		t.Fatalf("ValidateUI(example) = %v", err)
	}
	if err := ValidateUI(nil); err != nil {
		t.Fatalf("ValidateUI(nil) = %v, want nil: the body is optional", err)
	}
}

// uiWith builds a body from component JSON objects.
func uiWith(components ...string) json.RawMessage {
	return json.RawMessage(`{"components": [` + strings.Join(components, ",") + `]}`)
}

func TestValidateUIRejectsBadBodiesWithExpectedAndFound(t *testing.T) {
	text := func(id, txt string) string {
		return fmt.Sprintf(`{"id": %q, "component": "Text", "text": %q}`, id, txt)
	}
	col := func(id string, kids ...string) string {
		b, _ := json.Marshal(kids)
		return fmt.Sprintf(`{"id": %q, "component": "Column", "children": %s}`, id, b)
	}
	deep := []string{}
	for i := 0; i < 12; i++ {
		deep = append(deep, col(fmt.Sprintf("c%d", i), fmt.Sprintf("c%d", i+1)))
	}
	deep[0] = col("root", "c1")
	deep = append(deep, text("c12", "bottom"))
	many := []string{}
	kids := []string{}
	for i := 0; i < MaxUIComponents; i++ {
		kids = append(kids, fmt.Sprintf("t%d", i))
		many = append(many, text(fmt.Sprintf("t%d", i), "x"))
	}
	many = append(many, col("root", kids...))

	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"not json":          {json.RawMessage(`{`), []string{"JSON"}},
		"array":             {json.RawMessage(`[]`), []string{"object", "components"}},
		"no components":     {json.RawMessage(`{}`), []string{"components"}},
		"empty components":  {uiWith(), []string{"root"}},
		"no root":           {uiWith(text("a", "x")), []string{`"root"`}},
		"duplicate id":      {uiWith(col("root", "a"), text("a", "x"), text("a", "y")), []string{"duplicate", `"a"`}},
		"missing id":        {uiWith(`{"component": "Text", "text": "x"}`), []string{"id"}},
		"unknown component": {uiWith(col("root", "b"), `{"id": "b", "component": "Button", "child": "x"}`), []string{`"Button"`, "Text, Column, Row, List, Card, Divider, Image"}},
		"missing child":     {uiWith(col("root", "ghost")), []string{`"ghost"`}},
		"cycle":             {uiWith(col("root", "a"), col("a", "root")), []string{"root"}},
		"shared child":      {uiWith(col("root", "a", "b"), col("b", "a"), text("a", "x")), []string{`"a"`, "more than one parent"}},
		"unreachable":       {uiWith(col("root"), text("lost", "x")), []string{`"lost"`, "not reachable"}},
		"text missing":      {uiWith(`{"id": "root", "component": "Text"}`), []string{"text"}},
		"text binding":      {uiWith(`{"id": "root", "component": "Text", "text": {"@path": "/x"}}`), []string{"text", "string"}},
		"text variant":      {uiWith(`{"id": "root", "component": "Text", "text": "x", "variant": "blink"}`), []string{`"blink"`, "caption", "h1, h2, h3"}},
		"text h4":           {uiWith(`{"id": "root", "component": "Text", "text": "x", "variant": "h4"}`), []string{`"h4"`, "h3"}},
		"children not ids":  {uiWith(`{"id": "root", "component": "Column", "children": {"path": "/xs", "componentId": "t"}}`), []string{"children", "ids"}},
		"card no child":     {uiWith(`{"id": "root", "component": "Card"}`), []string{"child"}},
		"divider axis":      {uiWith(`{"id": "root", "component": "Divider", "axis": "diagonal"}`), []string{`"diagonal"`, "horizontal"}},
		"list direction":    {uiWith(`{"id": "root", "component": "List", "children": [], "direction": "up"}`), []string{`"up"`, "vertical"}},
		"image javascript":  {uiWith(`{"id": "root", "component": "Image", "url": "javascript:alert(1)"}`), []string{"url", "http"}},
		"image relative":    {uiWith(`{"id": "root", "component": "Image", "url": "/etc/passwd"}`), []string{"url", "http"}},
		"image data":        {uiWith(`{"id": "root", "component": "Image", "url": "data:image/png;base64,AAAA"}`), []string{"url", "http"}},
		"too deep":          {uiWith(deep...), []string{"depth", fmt.Sprint(MaxUIDepth)}},
		"too many":          {uiWith(many...), []string{"components", fmt.Sprint(MaxUIComponents)}},
		"too big":           {uiWith(text("root", strings.Repeat("x", MaxUIBytes))), []string{"bytes", fmt.Sprint(MaxUIBytes)}},
	}
	for name, tc := range cases {
		err := ValidateUI(tc.body)
		if err == nil {
			t.Errorf("%s: ValidateUI = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
}

func TestCreateAndReplyKeepTheUIBody(t *testing.T) {
	led := inboxLedger(t)
	it, err := led.Create(&Item{
		Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "Disk alert on node-7?", Options: yesNo,
		UI: json.RawMessage(uiExample),
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := led.Get(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var want, have any
	_ = json.Unmarshal([]byte(uiExample), &want)
	if err := json.Unmarshal(got.UI, &have); err != nil || fmt.Sprint(have) != fmt.Sprint(want) {
		t.Fatalf("stored UI = %s (%v), want the example", got.UI, err)
	}
	var first any
	if len(got.Messages) == 0 || json.Unmarshal(got.Messages[0].UI, &first) != nil || fmt.Sprint(first) != fmt.Sprint(want) {
		t.Fatalf("first message UI = %s, want the item's", got.Messages[0].UI)
	}

	body := uiWith(`{"id": "root", "component": "Text", "text": "Rolled out", "variant": "caption"}`)
	rep, err := led.ReplyUI(it.ID, "", "Rolled out to two nodes.", "", body, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if last := rep.Messages[len(rep.Messages)-1]; !strings.Contains(string(last.UI), "Rolled out") {
		t.Fatalf("reply UI = %s, want the body", last.UI)
	}
}

func TestBadUIIsRefusedAndNothingIsStored(t *testing.T) {
	led := inboxLedger(t)
	bad := uiWith(`{"id": "root", "component": "Button", "child": "x"}`)
	if _, err := led.Create(&Item{Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "q?", Options: yesNo, UI: bad}); err == nil {
		t.Fatal("Create with an unknown component succeeded")
	}
	items, err := led.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("stored %d items after a refused create", len(items))
	}
	it, err := led.Create(&Item{Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "q?", Options: yesNo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.ReplyUI(it.ID, "", "update", "", bad, nil, false); err == nil {
		t.Fatal("ReplyUI with an unknown component succeeded")
	}
	got, _ := led.Get(it.ID)
	if len(got.Messages) != 1 {
		t.Fatalf("messages = %d after a refused reply, want 1", len(got.Messages))
	}
}

// Table and Chart are decide extensions that reuse the dashboard panel kinds.
const uiTableChart = `{"components": [
  {"id": "root", "component": "Column", "children": ["t", "c"]},
  {"id": "t", "component": "Table", "columns": ["PR", "CI", "Age"], "rows": [["#44152", "green", 2], ["#44125", "red", null], ["#44100", true, 1.5]]},
  {"id": "c", "component": "Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 41}, {"t": "2026-12-02T00:00:00Z", "v": 47.5}],
   "plan": [{"t": "2026-12-01T00:00:00Z", "v": 40}, {"t": "2026-12-09T00:00:00Z", "v": 80}],
   "unit": "%", "limit": 80, "projection": {"to": 80, "at": "2026-12-09T00:00:00Z"}}
]}`

func TestValidateUIAcceptsTableAndChart(t *testing.T) {
	if err := ValidateUI(json.RawMessage(uiTableChart)); err != nil {
		t.Fatalf("ValidateUI(table and chart) = %v", err)
	}
}

func TestValidateUIRejectsBadTablesAndCharts(t *testing.T) {
	root := func(c string) json.RawMessage { return uiWith(`{"id": "root", "component": ` + c + `}`) }
	cols := func(n int) string {
		b, _ := json.Marshal(make([]string, n))
		return string(b)
	}
	rows := func(n int) string {
		r := make([][]int, n)
		for i := range r {
			r[i] = []int{i}
		}
		b, _ := json.Marshal(r)
		return string(b)
	}
	points := func(n int) string {
		var p []string
		for i := 0; i < n; i++ {
			p = append(p, fmt.Sprintf(`{"t": "2026-12-01T00:%02d:%02dZ", "v": %d}`, (i/60)%60, i%60, i))
		}
		return "[" + strings.Join(p, ",") + "]"
	}
	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"table no columns":     {root(`"Table", "rows": []`), []string{"table", `"columns"`}},
		"table no rows":        {root(`"Table", "columns": ["a"]`), []string{"table", `"rows"`}},
		"table zero columns":   {root(`"Table", "columns": [], "rows": []`), []string{"columns", "at least 1"}},
		"table many columns":   {root(`"Table", "columns": ` + cols(MaxUITableColumns+1) + `, "rows": []`), []string{"columns", fmt.Sprint(MaxUITableColumns)}},
		"table many rows":      {root(`"Table", "columns": ["a"], "rows": ` + rows(MaxUITableRows+1)), []string{"rows", fmt.Sprint(MaxUITableRows)}},
		"table column binding": {root(`"Table", "columns": [{"path": "/x"}], "rows": []`), []string{"table"}},
		"table row object":     {root(`"Table", "columns": ["a"], "rows": [{"a": 1}]`), []string{"table"}},
		"table row width":      {root(`"Table", "columns": ["a", "b"], "rows": [["x", "y"], ["x", "y", "z"]]`), []string{"rows[1]", "3 cells", "want 2"}},
		"table cell object":    {root(`"Table", "columns": ["a", "b"], "rows": [["x", {"html": "<b>"}]]`), []string{"rows[0][1]", "scalar"}},
		"table cell list":      {root(`"Table", "columns": ["a"], "rows": [[[1, 2]]]`), []string{"rows[0][0]", "scalar"}},
		"chart no series":      {root(`"Chart"`), []string{"chart", `"series"`}},
		"chart empty series":   {root(`"Chart", "series": []`), []string{"series", "at least 1"}},
		"chart many points":    {root(`"Chart", "series": ` + points(MaxUIChartPoints+1)), []string{"series", fmt.Sprint(MaxUIChartPoints)}},
		"chart value string":   {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": "41"}]`), []string{"chart"}},
		"chart value huge":     {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 1e400}]`), []string{"chart"}},
		"chart missing t":      {root(`"Chart", "series": [{"v": 1}]`), []string{"series[0]", `"t"`}},
		"chart limit string":   {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 1}], "limit": "80"`), []string{"chart"}},
		"chart projection at":  {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 1}], "projection": {"to": 2, "at": "soon"}`), []string{"projection.at", "RFC 3339"}},
		"chart plan missing t": {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 1}], "plan": [{"v": 1}]`), []string{"plan[0]", `"t"`}},
		"chart plan many":      {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 1}], "plan": ` + points(MaxUIChartPoints+1)), []string{"plan", fmt.Sprint(MaxUIChartPoints)}},
		"chart unit object":    {root(`"Chart", "series": [{"t": "2026-12-01T00:00:00Z", "v": 1}], "unit": {"x": 1}`), []string{"chart"}},
		"unknown names both":   {root(`"Sheet"`), []string{`"Sheet"`, "Table, Chart"}},
	}
	for name, tc := range cases {
		err := ValidateUI(tc.body)
		if err == nil {
			t.Errorf("%s: ValidateUI = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
}

// BarChart is a decide extension: labelled values against a max.
const uiBarChart = `{"components": [
  {"id": "root", "component": "BarChart", "max": 4, "bars": [
    {"label": "funcs", "value": 4},
    {"label": "lines", "value": 59, "max": 59},
    {"label": "branches", "value": 13, "max": 15, "note": "2 error paths"},
    {"label": "empty", "value": 0}
  ]}
]}`

func TestValidateUIAcceptsBarChart(t *testing.T) {
	if err := ValidateUI(json.RawMessage(uiBarChart)); err != nil {
		t.Fatalf("ValidateUI(bar chart) = %v", err)
	}
	unit := uiWith(`{"id": "root", "component": "BarChart", "unit": "%", "bars": [{"label": "cov", "value": 87.5, "max": 100}]}`)
	if err := ValidateUI(unit); err != nil {
		t.Fatalf("ValidateUI(bar chart with unit) = %v", err)
	}
}

func TestValidateUIRejectsBadBarCharts(t *testing.T) {
	root := func(c string) json.RawMessage { return uiWith(`{"id": "root", "component": "BarChart", ` + c + `}`) }
	bars := func(n int) string {
		b := make([]string, n)
		for i := range b {
			b[i] = `{"label": "x", "value": 1, "max": 2}`
		}
		return "[" + strings.Join(b, ",") + "]"
	}
	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"no bars":            {root(`"max": 1`), []string{"bar chart", `missing "bars"`}},
		"bars object":        {root(`"bars": {"label": "x"}`), []string{`"bars" must be a list`, "an object"}},
		"zero bars":          {root(`"bars": []`), []string{`0 "bars"`, "at least 1"}},
		"many bars":          {root(`"bars": ` + bars(MaxUIBarChartBars+1)), []string{"bars", fmt.Sprint(MaxUIBarChartBars)}},
		"bar not object":     {root(`"bars": [3]`), []string{"bars[0]", "want an object", "a number"}},
		"bar null":           {root(`"bars": [null]`), []string{"bars[0]", "want an object", "null"}},
		"no label":           {root(`"bars": [{"value": 1, "max": 2}]`), []string{"bars[0]", `"label"`}},
		"label number":       {root(`"bars": [{"label": 1, "value": 1, "max": 2}]`), []string{"bars[0]", `"label"`}},
		"note object":        {root(`"bars": [{"label": "x", "value": 1, "max": 2, "note": {}}]`), []string{"bars[0]", `"note"`}},
		"no value":           {root(`"bars": [{"label": "x", "max": 2}]`), []string{"bars[0]", `missing "value"`}},
		"value string":       {root(`"bars": [{"label": "x", "value": "1", "max": 2}]`), []string{"bars[0]", `"value" must be a number`, "a string"}},
		"value null":         {root(`"bars": [{"label": "x", "value": null, "max": 2}]`), []string{"bars[0]", `"value"`, "null"}},
		"value huge":         {root(`"bars": [{"label": "x", "value": 1e400, "max": 2}]`), []string{"bars[0]", "finite", "1e400"}},
		"value negative":     {root(`"bars": [{"label": "x", "value": -1, "max": 2}]`), []string{"bars[0]", `"value" is -1`, "at least 0"}},
		"value above max":    {root(`"bars": [{"label": "lines", "value": 60, "max": 59}]`), []string{"bars[0]", `"value" 60 is above "max" 59`}},
		"above chart max":    {root(`"max": 4, "bars": [{"label": "a", "value": 4}, {"label": "b", "value": 5}]`), []string{"bars[1]", "above", `"max" 4`}},
		"no max anywhere":    {root(`"bars": [{"label": "x", "value": 1}]`), []string{"bars[0]", `no "max"`}},
		"bar max zero":       {root(`"bars": [{"label": "x", "value": 0, "max": 0}]`), []string{"bars[0]", `"max" must be above 0`}},
		"chart max zero":     {root(`"max": 0, "bars": [{"label": "x", "value": 0}]`), []string{"bar chart", `"max" must be above 0`}},
		"chart max string":   {root(`"max": "4", "bars": [{"label": "x", "value": 0}]`), []string{"bar chart", `"max" must be a number`}},
		"chart max negative": {root(`"max": -4, "bars": [{"label": "x", "value": 0}]`), []string{"bar chart", `"max" is -4`}},
		"unit object":        {root(`"unit": {"x": 1}, "bars": [{"label": "x", "value": 1, "max": 2}]`), []string{"bar chart", `"unit"`}},
	}
	for name, tc := range cases {
		err := ValidateUI(tc.body)
		if err == nil {
			t.Errorf("%s: ValidateUI = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
}

func TestValidateUITabs(t *testing.T) {
	ok := uiWith(`{"id": "root", "component": "Tabs", "tabs": [{"title": "Summary", "child": "a"}, {"title": "Logs", "child": "b"}]}`,
		`{"id": "a", "component": "Text", "text": "All green"}`, `{"id": "b", "component": "Text", "text": "no errors"}`)
	if err := ValidateUI(ok); err != nil {
		t.Fatalf("ValidateUI(tabs) = %v", err)
	}
	many := []string{}
	comps := []string{}
	for i := 0; i <= MaxUITabs; i++ {
		many = append(many, fmt.Sprintf(`{"title": "t%d", "child": "c%d"}`, i, i))
		comps = append(comps, fmt.Sprintf(`{"id": "c%d", "component": "Text", "text": "x"}`, i))
	}
	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"no tabs":       {uiWith(`{"id": "root", "component": "Tabs"}`), []string{"tabs"}},
		"empty":         {uiWith(`{"id": "root", "component": "Tabs", "tabs": []}`), []string{"tabs", "at least 1"}},
		"too many":      {uiWith(append([]string{`{"id": "root", "component": "Tabs", "tabs": [` + strings.Join(many, ",") + `]}`}, comps...)...), []string{"tabs", fmt.Sprint(MaxUITabs)}},
		"no title":      {uiWith(`{"id": "root", "component": "Tabs", "tabs": [{"child": "a"}]}`, `{"id": "a", "component": "Text", "text": "x"}`), []string{"tabs[0]", "title"}},
		"title binding": {uiWith(`{"id": "root", "component": "Tabs", "tabs": [{"title": {"@path": "/t"}, "child": "a"}]}`, `{"id": "a", "component": "Text", "text": "x"}`), []string{"title", "string"}},
		"no child":      {uiWith(`{"id": "root", "component": "Tabs", "tabs": [{"title": "A"}]}`), []string{"tabs[0]", "child"}},
		"ghost child":   {uiWith(`{"id": "root", "component": "Tabs", "tabs": [{"title": "A", "child": "ghost"}]}`), []string{`"ghost"`}},
		"shared child":  {uiWith(`{"id": "root", "component": "Tabs", "tabs": [{"title": "A", "child": "a"}, {"title": "B", "child": "a"}]}`, `{"id": "a", "component": "Text", "text": "x"}`), []string{"more than one parent"}},
		"not a list":    {uiWith(`{"id": "root", "component": "Tabs", "tabs": {"title": "A", "child": "a"}}`), []string{"tabs", "list"}},
	}
	for name, tc := range cases {
		err := ValidateUI(tc.body)
		if err == nil {
			t.Errorf("%s: ValidateUI = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
}

func TestValidateUIBadgesAndCellStates(t *testing.T) {
	ok := uiWith(`{"id": "root", "component": "Column", "children": ["b", "i", "t"]}`,
		`{"id": "b", "component": "Badge", "text": "CI green", "state": "ok"}`,
		`{"id": "i", "component": "Badge", "text": "draft"}`,
		`{"id": "t", "component": "Table", "columns": ["PR", "CI"], "rows": [
		  ["#1", {"text": "green", "state": "ok"}],
		  [{"text": 2}, {"text": "red", "state": "fail"}],
		  ["#3", null]]}`)
	if err := ValidateUI(ok); err != nil {
		t.Fatalf("ValidateUI(badges and cell states) = %v", err)
	}
	root := func(c string) json.RawMessage { return uiWith(`{"id": "root", "component": ` + c + `}`) }
	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"badge no text":      {root(`"Badge", "state": "ok"`), []string{`missing "text"`}},
		"badge bad state":    {root(`"Badge", "text": "x", "state": "red"`), []string{`"state" is "red"`, "ok, warn, fail, info"}},
		"badge state number": {root(`"Badge", "text": "x", "state": 1`), []string{`"state"`, "a number"}},
		"cell bad state":     {root(`"Table", "columns": ["a"], "rows": [[{"text": "x", "state": "green"}]]`), []string{"rows[0][0]", `"state" is "green"`}},
		"cell text object":   {root(`"Table", "columns": ["a"], "rows": [[{"text": {"b": 1}}]]`), []string{"rows[0][0]", `"text" must be a scalar`}},
		"cell no text":       {root(`"Table", "columns": ["a"], "rows": [[{"state": "ok"}]]`), []string{"rows[0][0]", "scalar"}},
	}
	for name, tc := range cases {
		err := ValidateUI(tc.body)
		if err == nil {
			t.Errorf("%s: ValidateUI = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
}

func TestValidateUIPullRequest(t *testing.T) {
	ok := uiWith(`{"id": "root", "component": "PullRequest", "url": "https://github.com/o/r/pull/45343",
	  "title": "costdown: pin image", "state": "open", "checks": "fail", "review": "approved", "note": "waits on #45341"}`)
	if err := ValidateUI(ok); err != nil {
		t.Fatalf("ValidateUI(pull request) = %v", err)
	}
	if err := ValidateUI(uiWith(`{"id": "root", "component": "PullRequest", "url": "https://x.test/1", "title": "t"}`)); err != nil {
		t.Fatalf("ValidateUI(bare pull request) = %v", err)
	}
	root := func(c string) json.RawMessage {
		return uiWith(`{"id": "root", "component": "PullRequest", ` + c + `}`)
	}
	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"no url":       {root(`"title": "t"`), []string{`missing "url"`}},
		"url relative": {root(`"url": "/pull/1", "title": "t"`), []string{`"url" must be an absolute http`}},
		"url js":       {root(`"url": "javascript:alert(1)", "title": "t"`), []string{`"url" must be an absolute http`}},
		"no title":     {root(`"url": "https://x.test/1"`), []string{`missing "title"`}},
		"bad state":    {root(`"url": "https://x.test/1", "title": "t", "state": "green"`), []string{`"state" is "green"`, "open, draft, merged, closed"}},
		"bad checks":   {root(`"url": "https://x.test/1", "title": "t", "checks": "ok"`), []string{`"checks" is "ok"`, "pass, pending, fail"}},
		"bad review":   {root(`"url": "https://x.test/1", "title": "t", "review": "lgtm"`), []string{`"review" is "lgtm"`}},
		"note number":  {root(`"url": "https://x.test/1", "title": "t", "note": 1`), []string{`"note"`}},
	}
	for name, tc := range cases {
		err := ValidateUI(tc.body)
		if err == nil {
			t.Errorf("%s: ValidateUI = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
}

func TestValidateUICode(t *testing.T) {
	for _, c := range []string{
		`{"id": "root", "component": "Code", "text": "x := 1"}`,
		`{"id": "root", "component": "Code", "text": "@@ -1 +1 @@\n-a\n+b", "variant": "diff"}`,
	} {
		if err := ValidateUI(uiWith(c)); err != nil {
			t.Errorf("ValidateUI(%s) = %v", c, err)
		}
	}
	for c, want := range map[string]string{
		`{"id": "root", "component": "Code"}`:                                   `missing "text"`,
		`{"id": "root", "component": "Code", "text": ["a"]}`:                    `"text" must be a literal string`,
		`{"id": "root", "component": "Code", "text": "x", "variant": "python"}`: `"variant" is "python", want one of plain, diff`,
	} {
		if err := ValidateUI(uiWith(c)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ValidateUI(%s) = %v, want %q", c, err, want)
		}
	}
}

func TestValidateUIDetails(t *testing.T) {
	ok := uiWith(`{"id": "root", "component": "Details", "summary": "Evidence (3 runs)", "open": false, "child": "c"}`,
		`{"id": "c", "component": "Text", "text": "run 1 failed"}`)
	if err := ValidateUI(ok); err != nil {
		t.Fatalf("ValidateUI(details) = %v", err)
	}
	for name, tc := range map[string]struct {
		body json.RawMessage
		want string
	}{
		"no summary":   {uiWith(`{"id": "root", "component": "Details", "child": "c"}`, `{"id": "c", "component": "Divider"}`), `missing "summary"`},
		"no child":     {uiWith(`{"id": "root", "component": "Details", "summary": "s"}`), `missing "child"`},
		"open string":  {uiWith(`{"id": "root", "component": "Details", "summary": "s", "open": "yes", "child": "c"}`, `{"id": "c", "component": "Divider"}`), `"open" must be a boolean`},
		"child absent": {uiWith(`{"id": "root", "component": "Details", "summary": "s", "child": "c"}`), `child "c", which does not exist`},
		"child unused": {uiWith(`{"id": "root", "component": "Details", "summary": "s", "child": "c"}`, `{"id": "c", "component": "Divider"}`, `{"id": "d", "component": "Divider"}`), `"d" is not reachable`},
	} {
		if err := ValidateUI(tc.body); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: ValidateUI = %v, want %q", name, err, tc.want)
		}
	}
}
