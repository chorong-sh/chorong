package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledQuotaResetsUsesRecipientProfile(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "quotapace")
	script := `#!/bin/sh
[ "$*" = 'status --json --profile=work' ] || exit 4
cat <<'EOF'
{"profiles":[
  {"profile":"other","windows":[{"window":"5h","latest":{"resetsAt":"2026-12-23T04:00:00Z"}}]},
  {"profile":"work","windows":[
    {"window":"5h","latest":{"resetsAt":"2026-12-20T04:00:00Z"}},
    {"window":"7d","latest":{"resetsAt":"2026-12-23T05:00:00Z"}},
    {"window":"30d","latest":{"resetsAt":"2027-01-01T00:00:00Z"}}
  ]}
]}
EOF
exit 3
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUOTAPACE_BIN", bin)
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	lookup := scheduledQuotaResets(map[string]string{"dev": "work"}, func() time.Time { return now })
	got := lookup("dev")
	if want := time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC); !got.FiveHour.Equal(want) {
		t.Fatalf("5h reset = %v, want %v", got.FiveHour, want)
	}
	if want := time.Date(2026, 12, 23, 5, 0, 0, 0, time.UTC); !got.Weekly.Equal(want) {
		t.Fatalf("weekly reset = %v, want %v", got.Weekly, want)
	}
	if same := lookup("work"); same != got {
		t.Fatalf("matching profile lookup = %+v, want %+v", same, got)
	}
	if unknown := lookup("unknown"); !unknown.FiveHour.IsZero() || !unknown.Weekly.IsZero() {
		t.Fatalf("unknown profile lookup = %+v, want no reset times", unknown)
	}
}

func TestDecodeScheduledQuotaResetsRequiresFutureReset(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	got := decodeScheduledQuotaResetsAt([]byte(`{"profiles":[{"profile":"work","windows":[
		{"window":"5h","latest":{"resetsAt":"2026-12-20T11:00:00Z"}},
		{"window":"7d","latest":{"resetsAt":"2026-12-23T05:00:00Z"}}
	]}]}`), "work", now)
	if !got.FiveHour.IsZero() {
		t.Fatalf("expired 5h reset = %v", got.FiveHour)
	}
	if want := time.Date(2026, 12, 23, 5, 0, 0, 0, time.UTC); !got.Weekly.Equal(want) {
		t.Fatalf("weekly reset = %v, want %v", got.Weekly, want)
	}
}
