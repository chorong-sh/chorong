package decide

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Input components (A2UI v1.0 basic catalog) let a human fill in values
// that travel with the answer. decide has no data model: "value" is a
// literal initial value, and the answer bubble, not a Button, submits.
// The answer stores what was submitted as answer.values, keyed by id.
const (
	MaxUIChoiceOptions = 50
	MaxUIInputText     = 4096
)

var (
	uiInputComponents   = []string{"CheckBox", "ChoicePicker", "TextField", "DateTimeInput", "Slider"}
	uiChoiceVariants    = []string{"multipleSelection", "mutuallyExclusive"}
	uiChoiceStyles      = []string{"checkbox", "chips"}
	uiTextFieldVariants = []string{"longText", "number", "shortText", "obscured"}
)

// uiInput is the properties of one input component.
type uiInput struct {
	Component    string          `json:"component"`
	Label        json.RawMessage `json:"label"`
	Value        json.RawMessage `json:"value"`
	Variant      json.RawMessage `json:"variant"`
	Placeholder  json.RawMessage `json:"placeholder"`
	Options      json.RawMessage `json:"options"`
	DisplayStyle json.RawMessage `json:"displayStyle"`
	Filterable   json.RawMessage `json:"filterable"`
	EnableDate   json.RawMessage `json:"enableDate"`
	EnableTime   json.RawMessage `json:"enableTime"`
	Min          json.RawMessage `json:"min"`
	Max          json.RawMessage `json:"max"`
	Steps        json.RawMessage `json:"steps"`
}

type uiChoice struct {
	Label *string `json:"label"`
	Value *string `json:"value"`
}

func isUIInput(component string) bool {
	for _, c := range uiInputComponents {
		if c == component {
			return true
		}
	}
	return false
}

// checkUIInput checks an input component's properties and its initial value.
func checkUIInput(raw json.RawMessage) error {
	var in uiInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("want an object, found %s", jsonKind(raw))
	}
	required := in.Component == "CheckBox" || in.Component == "TextField"
	if _, err := uiString(in.Label, "label", required); err != nil {
		return err
	}
	if len(in.Value) == 0 {
		return fmt.Errorf(`missing "value" (the initial value)`)
	}
	switch in.Component {
	case "ChoicePicker":
		if err := uiEnum(in.Variant, "variant", uiChoiceVariants); err != nil {
			return err
		}
		if err := uiEnum(in.DisplayStyle, "displayStyle", uiChoiceStyles); err != nil {
			return err
		}
		if _, err := uiBool(in.Filterable, "filterable"); err != nil {
			return err
		}
		if _, err := uiChoices(in.Options); err != nil {
			return err
		}
	case "TextField":
		if err := uiEnum(in.Variant, "variant", uiTextFieldVariants); err != nil {
			return err
		}
		if _, err := uiString(in.Placeholder, "placeholder", false); err != nil {
			return err
		}
	case "DateTimeInput":
		d, err := uiBool(in.EnableDate, "enableDate")
		if err != nil {
			return err
		}
		tm, err := uiBool(in.EnableTime, "enableTime")
		if err != nil {
			return err
		}
		if !d && !tm {
			return errors.New(`set "enableDate", "enableTime", or both to true`)
		}
		for _, f := range []struct {
			name string
			raw  json.RawMessage
		}{{"min", in.Min}, {"max", in.Max}} {
			s, err := uiString(f.raw, f.name, false)
			if err != nil {
				return err
			}
			if s != "" {
				if _, err := in.parseDateTime(s); err != nil {
					return fmt.Errorf("%q: %w", f.name, err)
				}
			}
		}
	case "Slider":
		if len(in.Max) == 0 {
			return errors.New(`missing "max" (a number)`)
		}
		lo, hi, err := in.sliderRange()
		if err != nil {
			return err
		}
		if lo >= hi {
			return fmt.Errorf(`"min" %g must be below "max" %g`, lo, hi)
		}
		if len(in.Steps) > 0 {
			var n int
			if err := json.Unmarshal(in.Steps, &n); err != nil || n < 1 {
				return fmt.Errorf(`"steps" must be an integer at least 1, found %s`, in.Steps)
			}
		}
	}
	return in.checkValue(in.Value)
}

// checkValue checks one value for this input, initial or submitted.
func (in uiInput) checkValue(v json.RawMessage) error {
	switch in.Component {
	case "CheckBox":
		if _, err := uiBool(v, "value"); err != nil {
			return err
		}
	case "ChoicePicker":
		var picked []string
		if err := json.Unmarshal(v, &picked); err != nil || picked == nil {
			return fmt.Errorf(`"value" must be a list of strings, found %s (data bindings are not supported)`, jsonKind(v))
		}
		choices, _ := uiChoices(in.Options)
		seen := map[string]bool{}
		for _, p := range picked {
			if _, ok := choices[p]; !ok {
				return fmt.Errorf("%q is not an option value", p)
			}
			if seen[p] {
				return fmt.Errorf("duplicate value %q", p)
			}
			seen[p] = true
		}
		if variant, _ := uiString(in.Variant, "variant", false); variant != "multipleSelection" && len(picked) > 1 {
			return fmt.Errorf("a mutuallyExclusive picker takes at most one value, found %d", len(picked))
		}
	case "TextField":
		s, err := uiString(v, "value", true)
		if err != nil {
			return err
		}
		if len(s) > MaxUIInputText {
			return fmt.Errorf(`"value" is %d bytes, want at most %d`, len(s), MaxUIInputText)
		}
		if variant, _ := uiString(in.Variant, "variant", false); variant == "number" && s != "" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
				return fmt.Errorf("a number field holds a number, found %q", s)
			}
		}
	case "DateTimeInput":
		s, err := uiString(v, "value", true)
		if err != nil || s == "" {
			return err
		}
		at, err := in.parseDateTime(s)
		if err != nil {
			return err
		}
		if lo, _ := uiString(in.Min, "min", false); lo != "" {
			if t, _ := in.parseDateTime(lo); at.Before(t) {
				return fmt.Errorf("%q is before min %q", s, lo)
			}
		}
		if hi, _ := uiString(in.Max, "max", false); hi != "" {
			if t, _ := in.parseDateTime(hi); at.After(t) {
				return fmt.Errorf("%q is after max %q", s, hi)
			}
		}
	case "Slider":
		f, err := uiNumber(v, "value")
		if err != nil {
			return err
		}
		lo, hi, _ := in.sliderRange()
		if f < lo || f > hi {
			return fmt.Errorf(`"value" %g is outside %g to %g`, f, lo, hi)
		}
	}
	return nil
}

func (in uiInput) sliderRange() (lo, hi float64, err error) {
	if len(in.Min) > 0 {
		if lo, err = uiNumber(in.Min, "min"); err != nil {
			return 0, 0, err
		}
	}
	hi, err = uiNumber(in.Max, "max")
	return lo, hi, err
}

// parseDateTime reads s in the layout the enabled parts call for.
func (in uiInput) parseDateTime(s string) (time.Time, error) {
	d, _ := uiBool(in.EnableDate, "enableDate")
	tm, _ := uiBool(in.EnableTime, "enableTime")
	var layouts []string
	switch {
	case d && tm:
		layouts = []string{"2006-01-02T15:04", "2006-01-02T15:04:05", time.RFC3339}
	case d:
		layouts = []string{"2006-01-02"}
	default:
		layouts = []string{"15:04", "15:04:05"}
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date in the form %s", s, strings.Join(layouts, " or "))
}

// uiChoices maps each option value to its label.
func uiChoices(raw json.RawMessage) (map[string]string, error) {
	var opts []uiChoice
	if len(raw) == 0 {
		return nil, errors.New(`missing "options" (a list of {"label", "value"})`)
	}
	if err := json.Unmarshal(raw, &opts); err != nil {
		return nil, fmt.Errorf(`"options" must be a list of {"label", "value"}, found %s`, jsonKind(raw))
	}
	if len(opts) < 1 || len(opts) > MaxUIChoiceOptions {
		return nil, fmt.Errorf(`%d "options", want at least 1 and at most %d`, len(opts), MaxUIChoiceOptions)
	}
	out := map[string]string{}
	for i, o := range opts {
		if o.Label == nil || o.Value == nil {
			return nil, fmt.Errorf(`options[%d]: want a string "label" and "value"`, i)
		}
		if _, dup := out[*o.Value]; dup {
			return nil, fmt.Errorf("options[%d]: duplicate value %q", i, *o.Value)
		}
		out[*o.Value] = *o.Label
	}
	return out, nil
}

func uiBool(raw json.RawMessage, field string) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, fmt.Errorf("%q must be a literal boolean, found %s (data bindings are not supported)", field, jsonKind(raw))
	}
	return b, nil
}

func uiNumber(raw json.RawMessage, field string) (float64, error) {
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		return 0, fmt.Errorf("%q must be a literal number, found %s (data bindings are not supported)", field, jsonKind(raw))
	}
	return f, nil
}

// uiInputsOf returns a body's input components by id, in body order.
func uiInputsOf(ui json.RawMessage) (map[string]uiInput, []string) {
	var body struct {
		Components []json.RawMessage `json:"components"`
	}
	if len(bytes.TrimSpace(ui)) == 0 || json.Unmarshal(ui, &body) != nil {
		return nil, nil
	}
	inputs := map[string]uiInput{}
	var order []string
	for _, c := range body.Components {
		var n struct {
			ID string `json:"id"`
			uiInput
		}
		if json.Unmarshal(c, &n) == nil && isUIInput(n.Component) {
			inputs[n.ID] = n.uiInput
			order = append(order, n.ID)
		}
	}
	return inputs, order
}

// CheckUIValues checks submitted values against the inputs of body ui and
// returns them compacted: an object keyed by input id, each value of the
// input's type. Inputs left out keep their initial value.
func CheckUIValues(ui, values json.RawMessage) (json.RawMessage, error) {
	inputs, _ := uiInputsOf(ui)
	if len(inputs) == 0 {
		return nil, errors.New("decide values: the question has no inputs")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(values, &m); err != nil || bytes.TrimSpace(values)[0] != '{' {
		return nil, fmt.Errorf("decide values: want an object keyed by input id, found %s", jsonKind(values))
	}
	if len(m) == 0 {
		return nil, errors.New("decide values: no values")
	}
	for id, v := range m {
		in, ok := inputs[id]
		if !ok {
			return nil, fmt.Errorf("decide values: %q is not an input of the question", id)
		}
		if err := in.checkValue(v); err != nil {
			return nil, fmt.Errorf("decide values: %s: %w", id, err)
		}
	}
	return compactUI(values), nil
}

// UIValuesSummary renders answered values as "label: value" lines in body
// order, for clients that do not render the body.
func UIValuesSummary(ui, values json.RawMessage) []string {
	inputs, order := uiInputsOf(ui)
	var m map[string]json.RawMessage
	if json.Unmarshal(values, &m) != nil {
		return nil
	}
	var out []string
	for _, id := range order {
		v, ok := m[id]
		if !ok {
			continue
		}
		in := inputs[id]
		label, _ := uiString(in.Label, "label", false)
		if label == "" {
			label = id
		}
		out = append(out, label+": "+in.show(v))
	}
	return out
}

func (in uiInput) show(v json.RawMessage) string {
	switch in.Component {
	case "CheckBox":
		if b, _ := uiBool(v, "value"); b {
			return "yes"
		}
		return "no"
	case "ChoicePicker":
		var picked []string
		_ = json.Unmarshal(v, &picked)
		choices, _ := uiChoices(in.Options)
		labels := make([]string, 0, len(picked))
		for _, p := range picked {
			labels = append(labels, choices[p])
		}
		if len(labels) == 0 {
			return "(none)"
		}
		return strings.Join(labels, ", ")
	case "Slider":
		f, _ := uiNumber(v, "value")
		return strconv.FormatFloat(f, 'g', -1, 64)
	case "TextField":
		if variant, _ := uiString(in.Variant, "variant", false); variant == "obscured" {
			return "(hidden)"
		}
	}
	s, _ := uiString(v, "value", false)
	if s == "" {
		return "(empty)"
	}
	return s
}
