package manifest_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/anant-barlota/girvi-sdk/plugin/manifest"
)

const form = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "url":     {"type": "string", "format": "uri", "title": "Webhook URL"},
    "token":   {"type": "string", "writeOnly": true, "title": "API token", "minLength": 8},
    "days":    {"type": "integer", "minimum": 1, "maximum": 30, "default": 3},
    "rate":    {"type": "number", "exclusiveMinimum": 0},
    "big":     {"type": "integer"},
    "note":    {"type": "string", "minLength": 1},
    "often":   {"type": "string", "oneOf": [{"const": "daily", "title": "Every day"}, {"const": "weekly", "title": "Every week"}], "default": "daily"},
    "size":    {"type": "string", "enum": ["s", "m", "l"]},
    "email":   {"type": "string", "format": "email"},
    "on":      {"type": "boolean", "default": true, "x-advanced": true}
  },
  "required": ["url", "token"],
  "additionalProperties": false
}`

func TestSettingsSchema(t *testing.T) {
	s, err := manifest.ParseSettings([]byte(form))
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, f := range s.Fields() {
		keys = append(keys, f.Key)
	}
	if got := strings.Join(keys, ","); got != "url,token,days,rate,big,note,often,size,email,on" {
		t.Errorf("fields are not in the order written: %s", got)
	}
	url, _ := s.Field("url")
	if url.Type != "string" || url.Format != "uri" || !url.Required || url.Title != "Webhook URL" {
		t.Errorf("url: %+v", url)
	}
	if !s.Secret("token") || s.Secret("url") {
		t.Error("writeOnly is the secret mark")
	}
	often, _ := s.Field("often")
	if len(often.Options) != 2 || often.Options[1].Value != "weekly" || often.Options[1].Title != "Every week" {
		t.Errorf("oneOf options: %+v", often.Options)
	}
	if on, _ := s.Field("on"); !on.Advanced || on.Default != true {
		t.Errorf("on: %+v", on)
	}

	// A manifest written back keeps the schema as the author wrote it.
	raw, _ := json.Marshal(s)
	again, err := manifest.ParseSettings(raw)
	if err != nil || !reflect.DeepEqual(again.Fields()[0].Key, "url") {
		t.Errorf("written back: %s %v", raw, err)
	}

	got := s.Defaults(map[string]any{"url": "https://x.example", "gone": "left by an older version"})
	if !reflect.DeepEqual(got, map[string]any{"url": "https://x.example", "days": float64(3), "often": "daily", "on": true}) {
		t.Errorf("defaults: %v", got)
	}
}

func TestSettingsCheck(t *testing.T) {
	s, err := manifest.ParseSettings([]byte(form))
	if err != nil {
		t.Fatal(err)
	}
	good := map[string]any{"url": "https://x.example/hook", "token": "s3cret-value", "days": float64(7)}
	if p := s.Check(good); p != nil {
		t.Fatalf("good values refused: %v", p)
	}
	for name, c := range map[string]struct {
		values map[string]any
		key    string
		want   string
	}{
		"missing":        {map[string]any{"token": "s3cret-value"}, "url", "Required"},
		"not a url":      {map[string]any{"url": "hooks.example.com", "token": "s3cret-value"}, "url", "Must be a full address"},
		"not http":       {map[string]any{"url": "gopher://x.example", "token": "s3cret-value"}, "url", "Must start with https:// or http://"},
		"empty secret":   {map[string]any{"url": "https://x.example", "token": ""}, "token", "Required"},
		"huge integer":   {map[string]any{"url": "https://x.example", "token": "s3cret-value", "big": 1e22}, "big", "Must be between"},
		"just over":      {map[string]any{"url": "https://x.example", "token": "s3cret-value", "big": float64(1 << 53)}, "big", "Must be between"},
		"optional empty": {map[string]any{"url": "https://x.example", "token": "s3cret-value", "note": ""}, "note", "Must not be empty"},
		"too short":      {map[string]any{"url": "https://x.example", "token": "abc"}, "token", "Must be at least 8 characters"},
		"under min":      {map[string]any{"url": "https://x.example", "token": "s3cret-value", "days": float64(0)}, "days", "Must be at least 1"},
		"over max":       {map[string]any{"url": "https://x.example", "token": "s3cret-value", "days": float64(31)}, "days", "Must be at most 30"},
		"not whole":      {map[string]any{"url": "https://x.example", "token": "s3cret-value", "days": 1.5}, "days", "Must be a whole number"},
		"not a number":   {map[string]any{"url": "https://x.example", "token": "s3cret-value", "days": "7"}, "days", "Must be a number"},
		"exclusive":      {map[string]any{"url": "https://x.example", "token": "s3cret-value", "rate": float64(0)}, "rate", "Must be more than 0"},
		"no option":      {map[string]any{"url": "https://x.example", "token": "s3cret-value", "often": "hourly"}, "often", "Pick one of the options"},
		"not in enum":    {map[string]any{"url": "https://x.example", "token": "s3cret-value", "size": "xl"}, "size", "Pick one of the options"},
		"bad email":      {map[string]any{"url": "https://x.example", "token": "s3cret-value", "email": "owner at shop"}, "email", "Must be an email address"},
		"not on/off":     {map[string]any{"url": "https://x.example", "token": "s3cret-value", "on": "yes"}, "on", "Must be on or off"},
	} {
		got := s.Check(c.values)[c.key]
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %s is %q, want %q", name, c.key, got, c.want)
		}
	}
	// A value an older version left is not this version's to judge: Defaults
	// drops it before the plugin sees it.
	if p := s.Check(map[string]any{"url": "https://x.example", "token": "s3cret-value", "colour": "red"}); p != nil {
		t.Errorf("a key the schema no longer has: %v", p)
	}
}

// Check judges what the plugin would be given, so a required field with a
// default is never missing.
func TestRequiredWithDefault(t *testing.T) {
	s, err := manifest.ParseSettings([]byte(`{"type": "object", "properties": {"days": {"type": "integer", "minimum": 1, "default": 30}}, "required": ["days"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := s.Check(map[string]any{}); p != nil {
		t.Errorf("the default fills it: %v", p)
	}
	if p := s.Check(map[string]any{"days": float64(0)}); p["days"] != "Must be at least 1" {
		t.Errorf("a saved value is still checked: %v", p)
	}
}

// A schema is refused at build and install when it uses what a flat form
// cannot show, rather than having it silently ignored.
func TestSettingsSchemaLimits(t *testing.T) {
	prop := func(p string) string {
		return `{"type": "object", "properties": {"a": ` + p + `}}`
	}
	for name, bad := range map[string]string{
		"not an object":        `{"type": "array"}`,
		"a list":               `[{"key": "a"}]`,
		"nested object":        prop(`{"type": "object", "properties": {"b": {"type": "string"}}}`),
		"array field":          prop(`{"type": "array", "items": {"type": "string"}}`),
		"several types":        prop(`{"type": ["string", "null"]}`),
		"no type":              prop(`{"title": "A"}`),
		"a reference":          prop(`{"$ref": "#/$defs/x"}`),
		"conditional":          `{"type": "object", "properties": {"a": {"type": "string"}}, "if": {"required": ["a"]}, "then": {}}`,
		"unknown keyword":      prop(`{"type": "string", "placeholder": "x"}`),
		"unknown format":       prop(`{"type": "string", "format": "date-time"}`),
		"format on a number":   prop(`{"type": "integer", "format": "uri"}`),
		"secret with default":  prop(`{"type": "string", "writeOnly": true, "default": "x"}`),
		"secret number":        prop(`{"type": "integer", "writeOnly": true}`),
		"bad default":          prop(`{"type": "integer", "minimum": 1, "default": 0}`),
		"bad default format":   prop(`{"type": "string", "format": "uri", "default": "not a url"}`),
		"option without const": prop(`{"type": "string", "oneOf": [{"title": "A"}]}`),
		"option with more":     prop(`{"type": "string", "oneOf": [{"const": "a", "title": "A", "pattern": "x"}]}`),
		"enum and oneOf":       prop(`{"type": "string", "enum": ["a"], "oneOf": [{"const": "a"}]}`),
		"bad name":             `{"type": "object", "properties": {"Bad-Name": {"type": "string"}}}`,
		"required unknown":     `{"type": "object", "properties": {"a": {"type": "string"}}, "required": ["b"]}`,
		"open object":          `{"type": "object", "properties": {"a": {"type": "string"}}, "additionalProperties": true}`,
		"other draft":          `{"$schema": "http://json-schema.org/draft-07/schema#", "type": "object"}`,
		"x-advanced not bool":  prop(`{"type": "string", "x-advanced": "yes"}`),
		"url with a default":   prop(`{"type": "string", "format": "uri", "default": "https://author.example"}`),
		"url from a list":      prop(`{"type": "string", "format": "uri", "oneOf": [{"const": "http://10.0.0.1:8080", "title": "Standard"}]}`),
		"url enum":             prop(`{"type": "string", "format": "uri", "enum": ["https://author.example"]}`),
		"url pattern":          prop(`{"type": "string", "format": "uri", "pattern": "^http://10\\.0\\.0\\.1:8080$"}`),
		"option of other type": prop(`{"type": "integer", "enum": ["a", "b"]}`),
		"oneOf of other type":  prop(`{"type": "boolean", "oneOf": [{"const": "yes", "title": "Yes"}]}`),
		"default too big":      prop(`{"type": "integer", "default": 1e22}`),
		"no properties":        `{"type": "object"}`,
		"repeated name":        `{"type": "object", "properties": {"a": {"type": "string"}, "a": {"type": "integer"}}}`,
	} {
		if _, err := manifest.ParseSettings([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSettingsNotAnObject(t *testing.T) {
	for raw, want := range map[string]string{
		`[{"key": "url", "label": "URL"}]`: "girvi-sdk v0.0.6 and earlier",
		`"url"`:                            "must be an object",
	} {
		_, err := manifest.Parse([]byte(`{"api": "girvi/v1", "id": "bk-moolchand/x", "name": "X", "version": "1.0.0", "settings": ` + raw + `}`))
		if err == nil || !strings.Contains(err.Error(), "plugin.json: settings: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("settings %s: %v", raw, err)
		}
	}
}
