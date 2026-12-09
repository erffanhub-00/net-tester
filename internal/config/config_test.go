package config

import (
	"path/filepath"
	"strings"
	"testing"
)

const validJSON = `{"categories": [
  {"name": "cdn", "description": "CDN endpoints", "targets": [
    {"host": "1.1.1.1", "port": 443, "method": "https"},
    {"host": "example.com", "port": 0, "method": "icmp"}
  ]},
  {"name": "dns", "description": "Resolvers", "targets": [
    {"host": "8.8.8.8", "port": 0, "method": "dns"}
  ]}
]}`

func TestParseValid(t *testing.T) {
	f, err := Parse([]byte(validJSON))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(f.Categories) != 2 {
		t.Fatalf("got %d categories, want 2", len(f.Categories))
	}
	if got := f.Names(); got[0] != "cdn" || got[1] != "dns" {
		t.Fatalf("Names = %v", got)
	}
	c, ok := f.Find("CDN")
	if !ok || c.Name != "cdn" {
		t.Fatalf("Find(CDN) = %v, %v", c, ok)
	}
}

func TestParseRejectsBadJSON(t *testing.T) {
	if _, err := Parse([]byte(`{oops`)); err == nil {
		t.Fatal("expected error for bad JSON")
	}
}

func TestParseRejectsEmptyCategories(t *testing.T) {
	if _, err := Parse([]byte(`{"categories": []}`)); err == nil {
		t.Fatal("expected error for empty categories")
	}
}

func TestParseRejectsDuplicateCategory(t *testing.T) {
	data := `{"categories": [
		{"name": "a", "targets": [{"host": "x", "port": 0, "method": "icmp"}]},
		{"name": "A", "targets": [{"host": "y", "port": 0, "method": "icmp"}]}
	]}`
	if _, err := Parse([]byte(data)); err == nil || !strings.Contains(err.Error(), "duplicate category") {
		t.Fatalf("expected duplicate category error, got %v", err)
	}
}

func TestParseRejectsDuplicateTarget(t *testing.T) {
	data := `{"categories": [
		{"name": "a", "targets": [
			{"host": "example.com", "port": 0, "method": "icmp"},
			{"host": "EXAMPLE.COM", "port": 0, "method": "ICMP"}
		]}
	]}`
	if _, err := Parse([]byte(data)); err == nil || !strings.Contains(err.Error(), "duplicate target") {
		t.Fatalf("expected duplicate target error, got %v", err)
	}
}

func TestValidateTarget(t *testing.T) {
	cases := []struct {
		t       Target
		wantErr string
	}{
		{Target{Host: "example.com", Method: "icmp"}, ""},
		{Target{Host: "example.com", Method: "ICMP"}, ""}, // normalized
		{Target{Host: "example.com", Port: 443, Method: "https"}, ""},
		{Target{Host: "8.8.8.8", Method: "dns"}, ""},
		{Target{Host: "", Method: "icmp"}, "host is empty"},
		{Target{Host: "-evil", Method: "icmp"}, "starts with '-'"},
		{Target{Host: "x", Method: "stratum"}, "unknown method"},
		{Target{Host: "x", Port: 0, Method: "tcp"}, "needs a port"},
		{Target{Host: "x", Port: 70000, Method: "tcp"}, "needs a port"},
		{Target{Host: "x", Port: 80, Method: "http"}, ""},
	}
	for i, c := range cases {
		err := ValidateTarget(&c.t)
		if c.wantErr == "" && err != nil {
			t.Errorf("case %d: unexpected error: %v", i, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("case %d: expected error containing %q, got %v", i, c.wantErr, err)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load("/nonexistent/categories.json"); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestSaveRoundTrip(t *testing.T) {
	f, err := Parse([]byte(validJSON))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	path := filepath.Join(t.TempDir(), "categories.json")
	if err := Save(path, f); err != nil {
		t.Fatalf("Save: %v", err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if len(back.Categories) != 2 || back.Categories[0].Name != "cdn" {
		t.Fatalf("round trip categories = %v", back.Names())
	}
	if back.Categories[0].Targets[0].Host != "1.1.1.1" || back.Categories[0].Targets[0].Port != 443 {
		t.Fatalf("round trip target = %+v", back.Categories[0].Targets[0])
	}
}

func TestValidateHost(t *testing.T) {
	valid := map[string]string{
		"example.com":          "example.com",
		"example.com.":         "example.com",
		"localhost":            "localhost",
		"x":                    "x",
		"xn--nxasmq6b.example": "xn--nxasmq6b.example",
		"1.1.1.1":              "1.1.1.1",
		"::1":                  "::1",
		"[::1]":                "::1",
		"2001:db8::1":          "2001:db8::1",
		"  example.com  ":      "example.com",
	}
	for in, want := range valid {
		got, err := ValidateHost(in)
		if err != nil || got != want {
			t.Errorf("ValidateHost(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	invalid := []string{
		"", "-f", "-evil.example", "a b", "a/b", `a\b`, "=cmd", "+cmd", "@cmd",
		"a=b", "a_b.example", "a..b", ".example.com", "example.com..",
		"-bad.example", "bad-.example", "999.1.1.1", "2130706433",
		"[1.1.1.1]", "[::1", "::1]", "fe80::1%eth0", "host:443",
		"exa\x00mple.com", "exa\x1bmple.com", "example.com/path",
		strings.Repeat("a", 64) + ".example",
		strings.Repeat("a.", 200) + "example",
	}
	for _, in := range invalid {
		if got, err := ValidateHost(in); err == nil {
			t.Errorf("ValidateHost(%q) = %q, want error", in, got)
		}
	}
}

func TestParseCaps(t *testing.T) {
	if _, err := Parse([]byte(strings.Repeat(" ", MaxConfigBytes+1))); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized config: err = %v, want too-large error", err)
	}

	var b strings.Builder
	b.WriteString(`{"categories": [`)
	for i := 0; i < MaxCategories+1; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name": "c` + itoa(i) + `", "targets": [{"host": "example.com", "method": "icmp"}]}`)
	}
	b.WriteString(`]}`)
	if _, err := Parse([]byte(b.String())); err == nil ||
		!strings.Contains(err.Error(), "too many categories") {
		t.Fatalf("too many categories: err = %v", err)
	}

	b.Reset()
	b.WriteString(`{"categories": [{"name": "big", "targets": [`)
	for i := 0; i < MaxTargetsPerCategory+1; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"host": "h` + itoa(i) + `.example", "method": "icmp"}`)
	}
	b.WriteString(`]}]}`)
	if _, err := Parse([]byte(b.String())); err == nil ||
		!strings.Contains(err.Error(), "too many targets") {
		t.Fatalf("too many targets: err = %v", err)
	}
}
