package decide

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// uiInputs is a body with one of each A2UI input component.
const uiInputs = `{"components": [
  {"id": "root", "component": "Column", "children": ["prs", "force", "why", "when", "risk", "at"]},
  {"id": "prs", "component": "ChoicePicker", "label": "PRs to enqueue", "variant": "multipleSelection",
   "options": [{"label": "#101 fix", "value": "101"}, {"label": "#102 docs", "value": "102"}, {"label": "#103 feat", "value": "103"}],
   "value": ["101"]},
  {"id": "force", "component": "CheckBox", "label": "Skip optibot", "value": false},
  {"id": "why", "component": "TextField", "label": "Note", "value": "", "placeholder": "optional"},
  {"id": "when", "component": "DateTimeInput", "label": "Merge after", "value": "", "enableDate": true, "enableTime": true},
  {"id": "risk", "component": "Slider", "label": "Risk", "min": 0, "max": 10, "value": 3, "steps": 10},
  {"id": "at", "component": "DateTimeInput", "label": "Day", "value": "2026-12-03", "enableDate": true,
   "min": "2026-12-01", "max": "2026-12-31"}
]}`

func TestValidateUIAcceptsInputs(t *testing.T) {
	if err := ValidateUI(json.RawMessage(uiInputs)); err != nil {
		t.Fatalf("ValidateUI(inputs) = %v", err)
	}
}

func TestValidateUIRejectsBadInputs(t *testing.T) {
	in := func(s string) json.RawMessage { return uiWith(`{"id": "root", "component": ` + s + `}`) }
	opts := `"options": [{"label": "A", "value": "a"}, {"label": "B", "value": "b"}]`
	many := []string{}
	for i := 0; i <= MaxUIChoiceOptions; i++ {
		many = append(many, fmt.Sprintf(`{"label": "o%d", "value": "o%d"}`, i, i))
	}
	cases := map[string]struct {
		body json.RawMessage
		want []string
	}{
		"checkbox no label":      {in(`"CheckBox", "value": true`), []string{"label"}},
		"checkbox binding":       {in(`"CheckBox", "label": "x", "value": {"@path": "/x"}`), []string{"value", "boolean", "bindings"}},
		"checkbox string":        {in(`"CheckBox", "label": "x", "value": "yes"`), []string{"value", "boolean"}},
		"choice no options":      {in(`"ChoicePicker", "value": []`), []string{"options"}},
		"choice empty options":   {in(`"ChoicePicker", "options": [], "value": []`), []string{"options", "at least 1"}},
		"choice too many":        {in(`"ChoicePicker", "options": [` + strings.Join(many, ",") + `], "value": []`), []string{"options", fmt.Sprint(MaxUIChoiceOptions)}},
		"choice dup value":       {in(`"ChoicePicker", "options": [{"label": "A", "value": "a"}, {"label": "B", "value": "a"}], "value": []`), []string{"duplicate", `"a"`}},
		"choice option shape":    {in(`"ChoicePicker", "options": [{"label": "A"}], "value": []`), []string{"options[0]", "value"}},
		"choice unknown value":   {in(`"ChoicePicker", ` + opts + `, "value": ["z"]`), []string{`"z"`, "not an option"}},
		"choice exclusive two":   {in(`"ChoicePicker", ` + opts + `, "value": ["a", "b"]`), []string{"mutuallyExclusive", "at most one"}},
		"choice variant":         {in(`"ChoicePicker", "variant": "any", ` + opts + `, "value": []`), []string{`"any"`, "multipleSelection"}},
		"choice display":         {in(`"ChoicePicker", "displayStyle": "wheel", ` + opts + `, "value": []`), []string{`"wheel"`, "chips"}},
		"choice value binding":   {in(`"ChoicePicker", ` + opts + `, "value": {"@path": "/x"}`), []string{"value", "list of strings"}},
		"text no value":          {in(`"TextField", "label": "x"`), []string{"value"}},
		"text variant":           {in(`"TextField", "label": "x", "value": "", "variant": "date"`), []string{`"date"`, "longText"}},
		"text number":            {in(`"TextField", "label": "x", "value": "abc", "variant": "number"`), []string{"number", `"abc"`}},
		"text too long":          {in(`"TextField", "label": "x", "value": "` + strings.Repeat("x", MaxUIInputText+1) + `"`), []string{"value", fmt.Sprint(MaxUIInputText)}},
		"datetime neither":       {in(`"DateTimeInput", "value": ""`), []string{"enableDate", "enableTime"}},
		"datetime bad date":      {in(`"DateTimeInput", "value": "12/03/2026", "enableDate": true`), []string{`"12/03/2026"`, "2006-01-02"}},
		"datetime below min":     {in(`"DateTimeInput", "value": "2026-11-30", "enableDate": true, "min": "2026-12-01"`), []string{"before", "min"}},
		"datetime enable string": {in(`"DateTimeInput", "value": "", "enableDate": "yes"`), []string{"enableDate", "boolean"}},
		"slider no max":          {in(`"Slider", "value": 1`), []string{"max"}},
		"slider min over max":    {in(`"Slider", "min": 5, "max": 5, "value": 5`), []string{"min", "max"}},
		"slider out of range":    {in(`"Slider", "max": 10, "value": 11`), []string{"value", "11", "10"}},
		"slider steps":           {in(`"Slider", "max": 10, "value": 1, "steps": 0`), []string{"steps", "at least 1"}},
		"slider string value":    {in(`"Slider", "max": 10, "value": "1"`), []string{"value", "number"}},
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

func TestCheckUIValues(t *testing.T) {
	ui := json.RawMessage(uiInputs)
	good := `{"prs": ["101", "103"], "force": true, "why": "ship it", "when": "2026-12-04T09:30", "risk": 7, "at": "2026-12-05"}`
	got, err := CheckUIValues(ui, json.RawMessage(good))
	if err != nil {
		t.Fatalf("CheckUIValues(good) = %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil || len(m) != 6 {
		t.Fatalf("stored values = %s (%v), want all six", got, err)
	}
	if _, err := CheckUIValues(ui, json.RawMessage(`{"force": true}`)); err != nil {
		t.Fatalf("a partial answer = %v, want accepted: missing inputs keep their initial value", err)
	}
	bad := map[string]struct {
		values string
		want   []string
	}{
		"not object":     {`["101"]`, []string{"object"}},
		"unknown id":     {`{"ghost": 1}`, []string{`"ghost"`, "not an input"}},
		"not an input":   {`{"root": 1}`, []string{`"root"`, "not an input"}},
		"wrong type":     {`{"force": "yes"}`, []string{"force", "boolean"}},
		"choice unknown": {`{"prs": ["999"]}`, []string{`"999"`, "not an option"}},
		"choice dup":     {`{"prs": ["101", "101"]}`, []string{"duplicate"}},
		"slider range":   {`{"risk": 99}`, []string{"risk", "99"}},
		"date format":    {`{"at": "tomorrow"}`, []string{"at", `"tomorrow"`}},
		"date after max": {`{"at": "2027-01-01"}`, []string{"after", "max"}},
		"text too long":  {`{"why": "` + strings.Repeat("x", MaxUIInputText+1) + `"}`, []string{"why", fmt.Sprint(MaxUIInputText)}},
		"html is text":   {`{"why": 5}`, []string{"why", "string"}},
		"empty":          {`{}`, []string{"no values"}},
	}
	for name, tc := range bad {
		_, err := CheckUIValues(ui, json.RawMessage(tc.values))
		if err == nil {
			t.Errorf("%s: CheckUIValues = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
	if _, err := CheckUIValues(nil, json.RawMessage(`{"x": 1}`)); err == nil || !strings.Contains(err.Error(), "no inputs") {
		t.Errorf("values on a body with no inputs = %v, want a no inputs error", err)
	}
}

func TestUIValuesSummary(t *testing.T) {
	ui := json.RawMessage(uiInputs)
	vals := json.RawMessage(`{"prs": ["101", "103"], "force": true, "why": "ship it", "risk": 7}`)
	want := []string{
		"PRs to enqueue: #101 fix, #103 feat",
		"Skip optibot: yes",
		"Note: ship it",
		"Risk: 7",
	}
	if got := UIValuesSummary(ui, vals); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("summary =\n%q\nwant\n%q", got, want)
	}
}

func TestAnswerKeepsInputValues(t *testing.T) {
	led := inboxLedger(t)
	it, err := led.Create(&Item{
		Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "Which PRs to enqueue?", Options: yesNo,
		UI: json.RawMessage(uiInputs),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.AnswerValuesAt(it.ID, "yes", ViaUI, json.RawMessage(`{"prs": ["999"]}`), time.Time{}); err == nil {
		t.Fatal("an answer with a bad value was stored")
	}
	if got, _ := led.Get(it.ID); got.Answer != nil {
		t.Fatalf("answer stored after a refused value: %+v", got.Answer)
	}
	got, err := led.AnswerValuesAt(it.ID, "yes", ViaUI, json.RawMessage(`{ "prs": ["102"], "force": true }`), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Answer.Values) != `{"prs":["102"],"force":true}` {
		t.Fatalf("answer.values = %s", got.Answer.Values)
	}
	last := got.Messages[len(got.Messages)-1]
	if string(last.Values) != string(got.Answer.Values) || last.OptionKey != "yes" {
		t.Fatalf("answer message = %+v, want the option and the values", last)
	}
	plain, err := led.Create(&Item{Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "q?", Options: yesNo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.AnswerValuesAt(plain.ID, "yes", ViaUI, json.RawMessage(`{"x": true}`), time.Time{}); err == nil {
		t.Fatal("values on an item with no inputs were stored")
	}
}
