// Package config loads and validates the categories file.
//
// Config model (simplified, by design):
//
//	{"categories": [{"name": "cdn", "description": "...",
//	  "targets": [{"host": "1.1.1.1", "port": 443, "method": "https"}]}]}
//
// A target is one host + one port + one method. There are no
// per-protocol port lists: a category simply groups targets, and a
// category may mix methods in a single run. Port is only required
// for tcp/http/https; icmp and dns targets use port 0.
package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
)

// Limits for untrusted config/import data. A categories file is
// small by design; these caps stop a shared/imported file from
// exhausting memory or turning one run into unbounded probing.
const (
	MaxConfigBytes         = 1 << 20 // 1 MiB
	MaxImportBytes         = 1 << 20 // 1 MiB
	MaxCategories          = 100
	MaxTargetsPerCategory  = 500
	MaxTargetsPerRun       = 500
	MaxTargetsTotal        = 2000
	MaxCategoryNameBytes   = 100
	MaxDescriptionBytes    = 500
	MaxHostBytes           = 253 // DNS name length limit
	maxImportSkipsRecorded = 1000
)

// Valid methods for a target.
const (
	MethodICMP  = "icmp"
	MethodTCP   = "tcp"
	MethodHTTP  = "http"
	MethodHTTPS = "https"
	MethodDNS   = "dns"
)

// Target is a single host to test.
type Target struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Method string `json:"method"`
}

// Key identifies a target for duplicate detection.
func (t Target) Key() string {
	return strings.ToLower(t.Method) + "://" + strings.ToLower(t.Host) + ":" + itoa(t.Port)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// Category is a named group of targets.
type Category struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Targets     []Target `json:"targets"`
}

// File is the on-disk categories file.
type File struct {
	Categories []Category `json:"categories"`
}

// ReadImportFile reads a config/import file with a hard size cap,
// so an oversized file is rejected without loading it whole.
func ReadImportFile(path string) ([]byte, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, MaxImportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxImportBytes {
		return nil, fmt.Errorf("file is too large (limit %d bytes)", MaxImportBytes)
	}
	return data, nil
}

// Load reads and validates a categories file from disk.
func Load(path string) (*File, error) {
	data, err := ReadImportFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read config %q: %w", path, err)
	}
	return Parse(data)
}

// Parse validates raw JSON config bytes.
func Parse(data []byte) (*File, error) {
	if len(data) > MaxConfigBytes {
		return nil, fmt.Errorf("config is too large (limit %d bytes)", MaxConfigBytes)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("invalid config JSON: %w", err)
	}
	if err := ValidateFile(&f); err != nil {
		return nil, err
	}
	return &f, nil
}

// ValidateFile checks a parsed categories file: category/target
// caps, names, duplicates, and every target. It normalizes target
// hosts and methods in place (see ValidateTarget).
func ValidateFile(f *File) error {
	return validateFile(f, false)
}

// validateFile is ValidateFile; allowEmptyCategories permits a
// category with no targets yet, which is the GUI's intermediate
// state between "Add category" and adding its first target. Files
// loaded from disk (Parse) are never allowed that state.
func validateFile(f *File, allowEmptyCategories bool) error {
	if f == nil || len(f.Categories) == 0 {
		return fmt.Errorf("config has no categories")
	}
	if len(f.Categories) > MaxCategories {
		return fmt.Errorf("config has too many categories (%d, limit %d)", len(f.Categories), MaxCategories)
	}
	seenNames := map[string]bool{}
	totalTargets := 0
	for ci := range f.Categories {
		c := &f.Categories[ci]
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" {
			return fmt.Errorf("category %d has no name", ci+1)
		}
		if len(c.Name) > MaxCategoryNameBytes {
			return fmt.Errorf("category name is too long (limit %d bytes)", MaxCategoryNameBytes)
		}
		if hasControl(c.Name) {
			return fmt.Errorf("category %q contains control characters", c.Name)
		}
		if len(c.Description) > MaxDescriptionBytes {
			return fmt.Errorf("category %q description is too long (limit %d bytes)", c.Name, MaxDescriptionBytes)
		}
		if hasControl(c.Description) {
			return fmt.Errorf("category %q description contains control characters", c.Name)
		}
		name := strings.ToLower(c.Name)
		if seenNames[name] {
			return fmt.Errorf("duplicate category name %q", c.Name)
		}
		seenNames[name] = true
		if len(c.Targets) == 0 && !allowEmptyCategories {
			return fmt.Errorf("category %q has no targets", c.Name)
		}
		if len(c.Targets) > MaxTargetsPerCategory {
			return fmt.Errorf("category %q has too many targets (%d, limit %d)", c.Name, len(c.Targets), MaxTargetsPerCategory)
		}
		totalTargets += len(c.Targets)
		if totalTargets > MaxTargetsTotal {
			return fmt.Errorf("config has too many targets (limit %d)", MaxTargetsTotal)
		}
		seenTargets := map[string]bool{}
		for ti := range c.Targets {
			t := &c.Targets[ti]
			if err := ValidateTarget(t); err != nil {
				return fmt.Errorf("category %q target %d: %w", c.Name, ti+1, err)
			}
			k := t.Key()
			if seenTargets[k] {
				return fmt.Errorf("category %q has duplicate target %s", c.Name, k)
			}
			seenTargets[k] = true
		}
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// Save writes the categories file as indented JSON. The GUI uses
// it when the user edits categories or targets in the window.
// The file is validated (caps and targets) before writing, so an
// import or edit cannot persist an oversized/invalid config.
func Save(path string, f *File) error {
	if err := validateFile(f, true); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode config: %w", err)
	}
	if len(data)+1 > MaxConfigBytes {
		return fmt.Errorf("config is too large (limit %d bytes)", MaxConfigBytes)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("cannot write config %q: %w", path, err)
	}
	return nil
}

// ValidateHost is the single strict host validator, reused for
// config targets, bulk import, and Live Ping. It accepts a
// hostname, an IPv4 address, or an IPv6 address (bare or
// [bracketed], normalized to bare), and rejects anything that
// could become a ping option or break out into a URL/CSV/log:
// a leading '-', spaces or control characters, '/', '=', other
// punctuation, empty/overlong labels, and overlong hosts.
// A single trailing dot (FQDN form) is accepted and stripped.
func ValidateHost(raw string) (string, error) {
	host := strings.TrimSpace(raw)
	if host == "" {
		return "", fmt.Errorf("host is empty")
	}
	if len(host) > MaxHostBytes {
		return "", fmt.Errorf("host is too long (limit %d bytes)", MaxHostBytes)
	}
	if strings.HasPrefix(host, "-") {
		return "", fmt.Errorf("host %q starts with '-'", host)
	}
	for _, r := range host {
		if r <= ' ' || r == 0x7f {
			return "", fmt.Errorf("host %q contains spaces or control characters", host)
		}
	}
	// Bracketed IPv6, e.g. [::1].
	if strings.HasPrefix(host, "[") || strings.HasSuffix(host, "]") {
		if len(host) < 3 || !strings.HasPrefix(host, "[") || !strings.HasSuffix(host, "]") {
			return "", fmt.Errorf("invalid host %q", host)
		}
		inner := host[1 : len(host)-1]
		ip := net.ParseIP(inner)
		if ip == nil || !strings.Contains(inner, ":") {
			return "", fmt.Errorf("invalid bracketed host %q (want an IPv6 address)", host)
		}
		return ip.String(), nil
	}
	// Bare IPv4 or IPv6.
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), nil
	}
	if strings.Contains(host, ":") {
		return "", fmt.Errorf("invalid host %q", host)
	}
	// Hostname: dot-separated labels of letters, digits, and
	// interior hyphens (punycode xn-- labels fit this shape).
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", fmt.Errorf("host is empty")
	}
	labels := strings.Split(host, ".")
	allNumeric := true
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return "", fmt.Errorf("invalid host %q", host)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("invalid host %q", host)
		}
		for _, r := range label {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '-':
				allNumeric = false
			case r >= '0' && r <= '9':
			default:
				return "", fmt.Errorf("invalid host %q", host)
			}
		}
	}
	if allNumeric {
		// e.g. 999.1.1.1 or 2130706433: not a valid IPv4 address,
		// and some resolvers would reinterpret such forms.
		return "", fmt.Errorf("invalid host %q", host)
	}
	return host, nil
}

// ValidateTarget checks one target. Host is normalized by
// ValidateHost and method to lowercase.
func ValidateTarget(t *Target) error {
	host, err := ValidateHost(t.Host)
	if err != nil {
		return err
	}
	t.Host = host
	t.Method = strings.ToLower(strings.TrimSpace(t.Method))
	switch t.Method {
	case MethodICMP, MethodTCP, MethodHTTP, MethodHTTPS, MethodDNS:
	default:
		return fmt.Errorf("unknown method %q (want icmp, tcp, http, https or dns)", t.Method)
	}
	switch t.Method {
	case MethodTCP, MethodHTTP, MethodHTTPS:
		if t.Port < 1 || t.Port > 65535 {
			return fmt.Errorf("method %q needs a port between 1 and 65535, got %d", t.Method, t.Port)
		}
	case MethodICMP, MethodDNS:
		if t.Port < 0 || t.Port > 65535 {
			return fmt.Errorf("port out of range: %d", t.Port)
		}
	}
	return nil
}

// Find returns the category with the given name (case-insensitive).
func (f *File) Find(name string) (*Category, bool) {
	for i := range f.Categories {
		if strings.EqualFold(f.Categories[i].Name, name) {
			return &f.Categories[i], true
		}
	}
	return nil, false
}

// Names returns the category names in order.
func (f *File) Names() []string {
	out := make([]string, len(f.Categories))
	for i, c := range f.Categories {
		out[i] = c.Name
	}
	return out
}
