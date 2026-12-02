package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
)

// Settings is a plugin's settings form: the "settings" of plugin.json, a JSON
// Schema (draft 2020-12) for one object of a firm's values. Girvi draws the
// form from it and checks values against it when they are saved.
//
// Which schemas are allowed is in contract/plugin.schema.json: an object of
// flat fields, each a string, integer, number or boolean, with the keywords a
// form can show and Girvi checks. Two of them have a meaning in Girvi:
//
//   - "writeOnly": true marks a secret. Girvi stores it encrypted and never
//     shows it again.
//   - "format": "uri" is an address the plugin may send requests to: the one
//     the shop types, so the field can have no default.
//
// "x-advanced": true puts a field under Advanced. Fields keep the order they
// are written in.
type Settings struct {
	raw    json.RawMessage
	fields []Field
}

// Field is one property of the settings schema.
type Field struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"`             // string | integer | number | boolean
	Format      string   `json:"format,omitempty"` // uri | email
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Secret      bool     `json:"secret,omitempty"` // writeOnly
	Required    bool     `json:"required,omitempty"`
	Advanced    bool     `json:"advanced,omitempty"` // x-advanced
	Default     any      `json:"default,omitempty"`
	Options     []Option `json:"options,omitempty"` // enum, or oneOf of const and title
	// Schema is the field's own schema, for limits a form can show (minimum,
	// maxLength and so on).
	Schema json.RawMessage `json:"schema"`

	s        *jsonschema.Schema
	resolved *jsonschema.Resolved
}

// Option is one allowed value of a field.
type Option struct {
	Value any    `json:"value"`
	Title string `json:"title,omitempty"`
}

func (s Settings) MarshalJSON() ([]byte, error) {
	if s.raw == nil {
		return []byte("null"), nil
	}
	return s.raw, nil
}

// UnmarshalJSON reads and checks a settings schema, so a manifest read back
// from anywhere has its settings ready to use.
func (s *Settings) UnmarshalJSON(raw []byte) error {
	parsed, err := ParseSettings(raw)
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// IsZero reports whether the plugin has no settings.
func (s Settings) IsZero() bool { return s.raw == nil }

// ParseSettings reads a settings schema and checks it is one Girvi can show.
func ParseSettings(raw []byte) (Settings, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return Settings{}, nil
	}
	bad := func(err error) (Settings, error) { return Settings{}, fmt.Errorf("settings: %w", err) }
	switch raw[0] {
	case '{':
	case '[':
		// Plugins built with girvi-sdk v0.0.6 or earlier list their settings.
		return bad(errors.New("a list is the format of girvi-sdk v0.0.6 and earlier; this plugin needs rebuilding with a newer girvi-sdk"))
	default:
		return bad(errors.New("must be an object: a JSON Schema with properties"))
	}
	var shape struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return bad(err)
	}
	keys, _ := orderedKeys(shape.Properties) // properties must be an object: the schema check below says so
	var fieldSchemas map[string]json.RawMessage
	_ = json.Unmarshal(shape.Properties, &fieldSchemas)
	// Each field on its own first, in order, so a problem names its field.
	for _, key := range keys {
		if err := checkSchema(fieldRules, fieldSchemas[key]); err != nil {
			return bad(fmt.Errorf("%s: %w", key, err))
		}
	}
	if err := checkSchema(settingsRules, raw); err != nil {
		return bad(err)
	}
	if _, err := orderedKeys(shape.Properties); err != nil {
		return bad(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return bad(err)
	}
	// What a schema cannot say about a schema: that required names fields it
	// has, and that each default passes its field's own rules.
	for _, k := range schema.Required {
		if schema.Properties[k] == nil {
			return bad(fmt.Errorf("required names %q, which is not in properties", k))
		}
	}
	out := Settings{raw: raw}
	for _, key := range keys {
		s := schema.Properties[key]
		f := Field{
			Key: key, Type: s.Type, Format: s.Format, Title: s.Title, Description: s.Description,
			Secret: s.WriteOnly, Required: slices.Contains(schema.Required, key), Schema: fieldSchemas[key], s: s,
		}
		f.Advanced, _ = s.Extra["x-advanced"].(bool)
		for _, v := range s.Enum {
			f.Options = append(f.Options, Option{Value: v})
		}
		for _, o := range s.OneOf {
			f.Options = append(f.Options, Option{Value: *o.Const, Title: o.Title})
		}
		for _, o := range f.Options {
			if p := f.typeProblem(o.Value); p != "" {
				return bad(fmt.Errorf("%s: the option %v is not allowed: %s", key, o.Value, p))
			}
		}
		var err error
		if f.resolved, err = s.Resolve(nil); err != nil {
			return bad(fmt.Errorf("%s: %w", key, err))
		}
		if s.Default != nil {
			_ = json.Unmarshal(s.Default, &f.Default)
			if p := f.problem(f.Default); p != "" {
				return bad(fmt.Errorf("%s: the default is not allowed: %s", key, p))
			}
		}
		out.fields = append(out.fields, f)
	}
	return out, nil
}

// Fields are the schema's properties, in the order they are written.
func (s Settings) Fields() []Field { return s.fields }

// Field returns the property named key.
func (s Settings) Field(key string) (Field, bool) {
	i := slices.IndexFunc(s.fields, func(f Field) bool { return f.Key == key })
	if i < 0 {
		return Field{}, false
	}
	return s.fields[i], true
}

// Secret reports whether key is a writeOnly field.
func (s Settings) Secret(key string) bool {
	f, ok := s.Field(key)
	return ok && f.Secret
}

// Defaults returns values with each missing field's default filled in, and
// only the fields the schema declares: a value left by an older version is
// not this code's to read.
func (s Settings) Defaults(values map[string]any) map[string]any {
	out := map[string]any{}
	for _, f := range s.fields {
		if v, ok := values[f.Key]; ok {
			out[f.Key] = v
		} else if f.Default != nil {
			out[f.Key] = f.Default
		}
	}
	return out
}

// Required is what Check reports for a required field with no value.
const Required = "Required"

// Check validates one firm's values and returns what is wrong with each
// field, by key, in words for the settings form; nil if nothing is. It checks
// what the plugin would be given: a missing value takes its field's default,
// and a value the schema does not declare (left by an older version) is
// ignored, as Defaults drops it. Empty text counts as missing for a required
// field, since the plugin's Settings struct relies on it being filled in.
func (s Settings) Check(values map[string]any) map[string]string {
	problems := map[string]string{}
	for _, f := range s.fields {
		v, ok := values[f.Key]
		if !ok && f.Default != nil {
			v, ok = f.Default, true
		}
		if !ok || (f.Required && v == "") {
			if f.Required {
				problems[f.Key] = Required
			}
			continue
		}
		if p := f.problem(v); p != "" {
			problems[f.Key] = p
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// problem checks one value against its field. Google's validator decides; it
// does not check "format", so Girvi checks the two formats it allows. The
// field's own limits give the words.
func (f Field) problem(v any) string {
	if p := f.typeProblem(v); p != "" {
		return p
	}
	if _, text := v.(string); text {
		if p := formatProblem(f, v); p != "" {
			return p
		}
	}
	if err := f.resolved.Validate(v); err != nil {
		return f.explain(v)
	}
	return ""
}

// maxSafeInteger is the largest integer a JSON number carries exactly, and
// well inside the int64 a plugin's Settings struct reads an integer into.
const maxSafeInteger = 1<<53 - 1

// typeProblem checks that v is of the field's type, and an integer one a
// plugin can read.
func (f Field) typeProblem(v any) string {
	switch f.Type {
	case "boolean":
		if _, ok := v.(bool); !ok {
			return "Must be on or off"
		}
	case "string":
		if _, ok := v.(string); !ok {
			return "Must be text"
		}
	case "integer", "number":
		n, ok := v.(float64)
		if !ok {
			return "Must be a number"
		}
		if f.Type == "integer" {
			if n != math.Trunc(n) {
				return "Must be a whole number"
			}
			if math.Abs(n) > maxSafeInteger {
				return "Must be between -" + num(maxSafeInteger) + " and " + num(maxSafeInteger)
			}
		}
	}
	return ""
}

func formatProblem(f Field, v any) string {
	text, _ := v.(string)
	switch f.Format {
	case "uri":
		u, err := url.Parse(text)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return "Must be a full address, like https://example.com/hook"
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return "Must start with https:// or http://"
		}
	case "email":
		a, err := mail.ParseAddress(text)
		if err != nil || a.Address != text {
			return "Must be an email address, like owner@example.com"
		}
	}
	return ""
}

// explain says why the validator refused v, from the limits of a flat field.
// v is already of the field's type (see typeProblem).
func (f Field) explain(v any) string {
	s := f.s
	if len(f.Options) > 0 {
		return "Pick one of the options"
	}
	switch f.Type {
	case "string":
		text := v.(string)
		n := utf8.RuneCountInString(text)
		if s.MinLength != nil && n < *s.MinLength {
			if *s.MinLength == 1 {
				if f.Required {
					return Required
				}
				return "Must not be empty"
			}
			return fmt.Sprintf("Must be at least %d characters", *s.MinLength)
		}
		if s.MaxLength != nil && n > *s.MaxLength {
			return fmt.Sprintf("Must be at most %d characters", *s.MaxLength)
		}
		if s.Pattern != "" {
			if re, err := regexp.Compile(s.Pattern); err == nil && !re.MatchString(text) {
				if f.Description != "" {
					return "Not in the expected form: " + f.Description
				}
				return "Not in the expected form"
			}
		}
	case "integer", "number":
		n := v.(float64)
		switch {
		case s.Minimum != nil && n < *s.Minimum:
			return "Must be at least " + num(*s.Minimum)
		case s.Maximum != nil && n > *s.Maximum:
			return "Must be at most " + num(*s.Maximum)
		case s.ExclusiveMinimum != nil && n <= *s.ExclusiveMinimum:
			return "Must be more than " + num(*s.ExclusiveMinimum)
		case s.ExclusiveMaximum != nil && n >= *s.ExclusiveMaximum:
			return "Must be less than " + num(*s.ExclusiveMaximum)
		case s.MultipleOf != nil:
			return "Must be a multiple of " + num(*s.MultipleOf)
		}
	}
	return "Not allowed"
}

func num(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

// orderedKeys reads a JSON object's keys in the order they are written: JSON
// Schema has no keyword for the order of a form's fields.
func orderedKeys(raw json.RawMessage) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("properties must be an object")
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := t.(string)
		if slices.Contains(keys, key) {
			return nil, fmt.Errorf("%q is listed twice", key)
		}
		keys = append(keys, key)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return keys, nil
}
