package config

import (
	"reflect"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestDiffKeysIdenticalReturnsEmpty(t *testing.T) {
	t.Parallel()

	a := Defaults()
	b := Defaults()
	if got := DiffKeys(a, b); len(got) != 0 {
		t.Fatalf("DiffKeys(Defaults, Defaults) = %v, want empty", got)
	}
}

func TestDiffKeysDetectsSortedChangesWithoutDuplicates(t *testing.T) {
	t.Parallel()

	a := Defaults()
	b := Defaults()
	b.TeamRequestDispatch = PolicyDryRun
	b.Policy.CIFix = PolicyAuto
	b.LoopQuietPause = 2 * time.Minute
	b.StateFile = "/tmp/other/state.json"
	b.MachineCheckouts = map[string]string{"linux2": "/src/repo"}
	b.MachineRepoCheckouts = map[string]map[string]string{"linux2": {"acme/widgets": "/src/widgets"}}
	b.OpenTabsCwd = map[string]string{"local": "/src/local"}
	b.OpenTabsRepoCwd = map[string]map[string]string{"local": {"acme/widgets": "/src/widgets"}}

	got := DiffKeys(a, b)
	want := []string{
		"loop_quiet_pause",
		"machine_checkouts",
		"open_tabs_cwd",
		"policy_ci_fix",
		"state_file",
		"team_request_dispatch",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("DiffKeys() = %v, want %v", got, want)
	}
}

func TestDiffKeysCoversAllConfigFields(t *testing.T) {
	t.Parallel()

	runtimeOnly := map[string]bool{
		"Checkout":   true,
		"TargetRepo": true,
		"TargetPane": true,
		"SourcePath": true,
	}

	base := Defaults()
	cfgType := reflect.TypeOf(base)
	for i := range cfgType.NumField() {
		f := cfgType.Field(i)
		if runtimeOnly[f.Name] || f.Name == "Policy" {
			continue
		}
		t.Run("Config."+f.Name, func(t *testing.T) {
			mut := Defaults()
			mutateField(t, reflect.ValueOf(&mut).Elem().Field(i))
			got := DiffKeys(base, mut)
			if len(got) != 1 {
				t.Fatalf("mutating Config.%s produced DiffKeys = %v, want exactly 1 key", f.Name, got)
			}
		})
	}

	policyType := reflect.TypeOf(base.Policy)
	for i := range policyType.NumField() {
		f := policyType.Field(i)
		t.Run("Policy."+f.Name, func(t *testing.T) {
			mut := Defaults()
			mutateField(t, reflect.ValueOf(&mut.Policy).Elem().Field(i))
			got := DiffKeys(base, mut)
			if len(got) != 1 {
				t.Fatalf("mutating Policy.%s produced DiffKeys = %v, want exactly 1 key", f.Name, got)
			}
		})
	}
}

func mutateField(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Interface().(type) {
	case string:
		v.SetString(v.String() + "-changed")
	case bool:
		v.SetBool(!v.Bool())
	case int:
		v.SetInt(v.Int() + 1)
	case time.Duration:
		v.SetInt(int64(v.Interface().(time.Duration) + time.Second))
	case []string:
		v.Set(reflect.ValueOf([]string{"changed-entry"}))
	case map[string]string:
		v.Set(reflect.ValueOf(map[string]string{"k": "v"}))
	case map[string]map[string]string:
		v.Set(reflect.ValueOf(map[string]map[string]string{"m": {"acme/widgets": "/changed"}}))
	case *regexp.Regexp:
		v.Set(reflect.ValueOf(regexp.MustCompile(`CHANGED-[0-9]+`)))
	case []*regexp.Regexp:
		v.Set(reflect.ValueOf([]*regexp.Regexp{regexp.MustCompile(`changed-pattern`)}))
	default:
		t.Fatalf("unhandled field type %s in TestDiffKeysCoversAllConfigFields", v.Type())
	}
}
