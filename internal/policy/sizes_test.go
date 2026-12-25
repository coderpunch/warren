package policy

import (
	"strings"
	"testing"
	"time"
)

// A size above 8Pi does not fit in an int64 as milli-units. The check for a
// whole number of bytes must not refuse it, and must not accept a size that
// the parser of Kubernetes cannot hold.
func TestLargeSizes(t *testing.T) {
	file := func(field string) []byte {
		return []byte("policies:\n  - {id: a, name: A, scope: user, " + field + "}\n")
	}
	for _, size := range []string{"8Pi", "9Pi", "16Pi", "1Ei"} {
		for _, field := range []string{"storage: {size: " + size + "}", "resources: {limits: {memory: " + size + "}}"} {
			if _, err := Parse(file(field)); err != nil {
				t.Errorf("%s: %v, want no error for a whole number of bytes", field, err)
			}
		}
	}
	for _, size := range []string{"2Ei", "8E", "8Ei", "16Ei", "10E", "9223372036854775808", "100000000000000000000"} {
		for _, field := range []string{"storage: {size: " + size + "}", "resources: {limits: {memory: " + size + "}}", "resources: {limits: {ephemeral-storage: " + size + "}}"} {
			_, err := Parse(file(field))
			if err == nil || !strings.Contains(err.Error(), "maximum") {
				t.Errorf("%s: %v, want an error that gives the maximum", field, err)
			}
		}
	}
	// The rule for a part of a byte stays.
	for _, size := range []string{"1500m", "1048576.5", "1048576.0000000001"} {
		_, err := Parse(file("storage: {size: \"" + size + "\"}"))
		if err == nil || !strings.Contains(err.Error(), "whole number of bytes") {
			t.Errorf("storage.size %s: %v, want an error for a part of a byte", size, err)
		}
	}
}

// The parser of Kubernetes calculates each digit of a value. For a large
// exponent or a very long text, that takes seconds. Warren examines the
// length and the exponent first. Each usual form of an exponent stays valid.
func TestQuantityWithALargeExponent(t *testing.T) {
	files := map[string]func(string) string{
		"requests.cpu": func(v string) string {
			return "policies:\n  - {id: a, name: A, scope: user, resources: {limits: {cpu: \"1000000\"}, requests: {cpu: \"" + v + "\"}}}\n"
		},
		"limits.cpu": func(v string) string {
			return "policies:\n  - {id: a, name: A, scope: user, resources: {limits: {cpu: \"" + v + "\"}}}\n"
		},
		"templates.limits.cpu": func(v string) string {
			return "templates: {enabled: true, limits: {cpu: \"" + v + "\"}}\npolicies:\n  - {id: a, name: A, scope: user}\n"
		},
		"storage.size": func(v string) string {
			return "policies:\n  - {id: a, name: A, scope: user, storage: {size: \"" + v + "\"}}\n"
		},
	}
	for name, file := range files {
		for _, value := range []string{"1e3000000", "1E+3000000", "1e100", "1." + strings.Repeat("0", 255*1024)} {
			start := time.Now()
			_, err := Parse([]byte(file(value)))
			if err == nil || !strings.Contains(err.Error(), "line ") || !strings.Contains(err.Error(), "is not a quantity") {
				t.Errorf("%s: %.40s: error = %.200v, want the line and \"is not a quantity\"", name, value, err)
			}
			if passed := time.Since(start); passed > 500*time.Millisecond {
				t.Errorf("%s: %.40s: Parse used %s", name, value, passed)
			}
		}
		if name == "storage.size" {
			continue
		}
		for _, value := range []string{"5e-1", "5E-1", "5e-001", "1e+0002", "1e3", "500m", "0.5", "2", "0." + strings.Repeat("0", 50) + "1e51"} {
			if _, err := Parse([]byte(file(value))); err != nil {
				t.Errorf("%s: %s: %v, want no error", name, value, err)
			}
		}
	}
}
