package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	for _, s := range []string{"v1.2.3", "1.2.3", "v2.0.0+incompatible"} {
		if _, ok := parseVersion(s); !ok {
			t.Errorf("parseVersion(%q) failed", s)
		}
	}
	for _, s := range []string{"v1.2", "v1.2.3-rc.1", "v0.0.0-20200101000000-abcdefabcdef", "v1.2.3+meta", "latest", "kustomize/v5.0.0"} {
		if _, ok := parseVersion(s); ok {
			t.Errorf("parseVersion(%q) succeeded", s)
		}
	}
	if compareVersions("v1.10.0", "v1.9.9") <= 0 || compareVersions("v1.2.3", "1.2.3") != 0 || compareVersions("v0.9.0", "v1.0.0") >= 0 {
		t.Error("compareVersions orders versions wrong")
	}
}

func TestGoVersionOrder(t *testing.T) {
	ordered := []string{"1.25.5", "1.26", "1.26.0", "1.26.11", "go1.27.0"}
	for i := 1; i < len(ordered); i++ {
		a, ok1 := parseGoVersion(ordered[i-1])
		b, ok2 := parseGoVersion(ordered[i])
		if !ok1 || !ok2 || a.compare(b) >= 0 {
			t.Errorf("%s must be before %s", ordered[i-1], ordered[i])
		}
	}
	if _, ok := parseGoVersion("1.26rc1"); ok {
		t.Error("release candidates are not Go versions here")
	}
	if v, _ := parseGoVersion("go1.26"); v.String() != "1.26" {
		t.Errorf("String() = %s", v)
	}
}

func TestEvidenceCheck(t *testing.T) {
	cases := []struct {
		name  string
		e     evidence
		error string
	}{
		{"old enough", evidence{Published: ago(73 * time.Hour)}, ""},
		{"fresh", evidence{Published: ago(71 * time.Hour)}, "less than 72 hours"},
		{"draft", evidence{Published: ago(1000 * time.Hour), Draft: true}, "draft"},
		{"prerelease", evidence{Published: ago(1000 * time.Hour), Prerelease: true}, "prerelease"},
		{"undated", evidence{}, "no publication time"},
		{"future", evidence{Published: testNow.Add(time.Hour)}, "future"},
		// A day counts from its end: 2026-11-30 ends at 12-01T00:00, 72 hours before testNow.
		{"date only, just old enough", evidence{Published: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), DateOnly: true}, ""},
		{"date only, too new", evidence{Published: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), DateOnly: true}, "less than 72 hours"},
		{"date only, today", evidence{Published: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), DateOnly: true}, "not published yet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.e.Version = "v1.0.0"
			err := tc.e.check(testNow)
			if tc.error == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Fatalf("got %v, want %q", err, tc.error)
			}
		})
	}
}

func TestModulePrerelease(t *testing.T) {
	cases := map[string]bool{
		"v1.2.3":                                    false,
		"v2.0.0+incompatible":                       false,
		"v1.2.3-rc.1":                               true,
		"v1.2.3-beta+incompatible":                  true,
		"v0.0.0-20260101000000-abcdefabcdef":        false,
		"v1.2.4-0.20260101000000-abcdefabcdef":      false,
		"v1.2.3-rc.1.0.20260101000000-abcdefabcdef": false,
		"v0.0.0-2026-abc":                           true,
	}
	for v, want := range cases {
		if got := modulePrerelease(v); got != want {
			t.Errorf("%s: got %v", v, got)
		}
	}
}
