package tool

import (
	"strings"
	"testing"

	"github.com/anant-barlota/girvi-sdk/plugin/manifest"
)

func manifestWith(t *testing.T, properties string) manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse([]byte(`{"id": "acme/hook", "name": "Hook", "version": "1.0.0", "api": "girvi/v1",
		"events": ["loan.created"], "settings": {"type": "object", "properties": ` + properties + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Two keys that would be the same Go name are refused, not written into a
// file that cannot compile.
func TestSettingsGoNamesMustDiffer(t *testing.T) {
	for _, props := range []string{
		`{"x1": {"type": "string"}, "x_1": {"type": "string"}}`,
		`{"a_b": {"type": "string"}, "a__b": {"type": "string"}}`,
	} {
		if _, err := GenerateSettings(manifestWith(t, props)); err == nil || !strings.Contains(err.Error(), "would both be") {
			t.Errorf("%s: %v", props, err)
		}
	}
}

// DefaultSettings holds each default, so a test starts from what Girvi sends.
func TestDefaultSettings(t *testing.T) {
	src, err := GenerateSettings(manifestWith(t, `{
		"name": {"type": "string", "default": "BK \"Moolchand\""},
		"days": {"type": "integer", "default": 30},
		"rate": {"type": "number", "default": 1.5},
		"on":   {"type": "boolean", "default": true},
		"note": {"type": "string"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Name: "BK \"Moolchand\"",`, "Days: 30,", "Rate: 1.5,", "On:   true,"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	if strings.Contains(string(src), "Note:") {
		t.Errorf("a field with no default is left nil:\n%s", src)
	}
}
