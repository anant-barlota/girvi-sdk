package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/anant-barlota/girvi-sdk/plugin/contract"
	"github.com/google/jsonschema-go/jsonschema"
)

// The rules for plugin.json are contract/plugin.schema.json, read by Google's
// JSON Schema package: the same file editors use to check plugin.json as it
// is typed. Parse adds only what a schema cannot say.
var schemas = sync.OnceValues(func() (resolvedSchemas, error) {
	var root jsonschema.Schema
	if err := json.Unmarshal(contract.Schema(), &root); err != nil {
		return resolvedSchemas{}, err
	}
	settings := root.Properties["settings"]
	var r resolvedSchemas
	var err error
	if r.manifest, err = root.Resolve(nil); err != nil {
		return r, err
	}
	if r.settings, err = settings.Resolve(nil); err != nil {
		return r, err
	}
	r.field, err = settings.Properties["properties"].AdditionalProperties.Resolve(nil)
	return r, err
})

type resolvedSchemas struct{ manifest, settings, field *jsonschema.Resolved }

// rules is one schema in plugin.schema.json, and where it is in the file.
type rules struct {
	pick func(resolvedSchemas) *jsonschema.Resolved
	at   string
}

var (
	manifestRules = rules{func(r resolvedSchemas) *jsonschema.Resolved { return r.manifest }, ""}
	settingsRules = rules{func(r resolvedSchemas) *jsonschema.Resolved { return r.settings }, "/properties/settings"}
	fieldRules    = rules{func(r resolvedSchemas) *jsonschema.Resolved { return r.field }, "/properties/settings/properties/properties/additionalProperties"}
)

// checkSchema validates a JSON document against one of the schemas.
func checkSchema(r rules, raw []byte) error {
	all, err := schemas()
	if err != nil {
		return fmt.Errorf("the plugin.json schema could not be read: %w", err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if err := r.pick(all).Validate(doc); err != nil {
		return explain(err, r.at)
	}
	return nil
}

// schemaTree is plugin.schema.json as plain JSON values, read once.
var schemaTree = sync.OnceValue(func() any {
	var tree any
	_ = json.Unmarshal(contract.Schema(), &tree)
	return tree
})

var schemaPointer = regexp.MustCompile(`validating (/[^:]*):`)

// explain turns a validation error into words. The validator says where in
// the schema a rule failed and what it was; a rule with a "$comment" in
// plugin.schema.json is explained by it instead.
func explain(err error, at string) error {
	msg := err.Error()
	what := msg
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		what = msg[i+2:]
	}
	if ptrs := schemaPointer.FindAllStringSubmatch(msg, -1); len(ptrs) > 0 {
		if comment := commentAt(at + ptrs[len(ptrs)-1][1]); comment != "" {
			return errors.New(comment)
		}
		if i := strings.Index(msg, ptrs[len(ptrs)-1][0]); i >= 0 {
			what = strings.TrimSpace(msg[i+len(ptrs[len(ptrs)-1][0]):])
		}
	}
	return errors.New(what)
}

// commentAt returns the "$comment" of the schema at a JSON pointer in
// plugin.schema.json, or of the "if"/"then" rule it is part of.
func commentAt(pointer string) string {
	node := schemaTree()
	comment := ""
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		switch n := node.(type) {
		case map[string]any:
			node = n[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i >= len(n) {
				return comment
			}
			node = n[i]
		default:
			return comment
		}
		if m, ok := node.(map[string]any); ok {
			if c, ok := m["$comment"].(string); ok {
				comment = c
			} else if part != "then" && part != "if" && part != "not" {
				comment = ""
			}
		}
	}
	return comment
}
