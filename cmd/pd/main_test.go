package main

import (
	"testing"
	"time"
)

func TestParseAt(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 8, 18, 30, 0, 0, loc)

	cases := []struct {
		name string
		in   string
		want time.Time
	}{
		{"earlier today", "09:15", time.Date(2026, 12, 8, 9, 15, 0, 0, loc)},
		{"still in the future means yesterday", "23:50", time.Date(2026, 12, 7, 23, 50, 0, 0, loc)},
		{"with seconds", "17:45:30", time.Date(2026, 12, 8, 17, 45, 30, 0, loc)},
		{"explicit datetime", "2026-12-07 17:45", time.Date(2026, 12, 7, 17, 45, 0, 0, loc)},
		{"rfc3339", "2026-12-07T17:45:00Z", time.Date(2026, 12, 7, 17, 45, 0, 0, loc)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseAt(c.in, now)
			if err != nil {
				t.Fatalf("parseAt(%q): %v", c.in, err)
			}
			if !got.Equal(c.want) {
				t.Errorf("parseAt(%q) = %s, want %s", c.in, got, c.want)
			}
		})
	}

	if _, err := parseAt("half past nine", now); err == nil {
		t.Error("garbage input should fail")
	}
}

func TestExtractGlobals(t *testing.T) {
	db, cfg, rest := extractGlobals([]string{"--db", "/tmp/x.db", "start", "-p", "api", "--config=/tmp/c.toml"})
	if db != "/tmp/x.db" || cfg != "/tmp/c.toml" {
		t.Errorf("globals = %q %q", db, cfg)
	}
	want := []string{"start", "-p", "api"}
	if len(rest) != len(want) {
		t.Fatalf("rest = %v, want %v", rest, want)
	}
	for i := range want {
		if rest[i] != want[i] {
			t.Fatalf("rest = %v, want %v", rest, want)
		}
	}
}
