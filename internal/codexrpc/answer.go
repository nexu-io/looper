package codexrpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

// answerIn finds the JSON in what the model said and checks it against the schema, for when the
// model server does not. Models like to put a fence or a sentence around it.
func answerIn(text string, schema json.RawMessage) (json.RawMessage, error) {
	from, to := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if from < 0 || to < from {
		return nil, errors.New("there is no JSON object in it")
	}
	raw := json.RawMessage(text[from : to+1])
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	var shape map[string]any
	if err := json.Unmarshal(schema, &shape); err != nil {
		return nil, fmt.Errorf("the schema: %w", err)
	}
	return raw, fits(value, shape, "answer")
}

// fits knows the part of JSON Schema that our own schemas use. Anything else in one is an error, so
// that nobody relies on a rule that is not checked.
func fits(value any, shape map[string]any, at string) error {
	for rule := range shape {
		if !slices.Contains([]string{"type", "enum", "anyOf", "items", "properties", "required", "additionalProperties", "description"}, rule) {
			return fmt.Errorf("%s: the schema rule %q is not supported", at, rule)
		}
	}
	if either, ok := shape["anyOf"].([]any); ok {
		var errs []error
		for _, one := range either {
			one, _ := one.(map[string]any)
			err := fits(value, one, at)
			if err == nil {
				return nil
			}
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	want, _ := shape["type"].(string)
	ok := false
	switch v := value.(type) {
	case nil:
		ok = want == "null"
	case bool:
		ok = want == "boolean"
	case string:
		ok = want == "string"
	case float64:
		ok = want == "number" || want == "integer" && v == math.Trunc(v)
	case []any:
		if ok = want == "array"; ok {
			items, _ := shape["items"].(map[string]any)
			for i, item := range v {
				if err := fits(item, items, fmt.Sprintf("%s[%d]", at, i)); err != nil {
					return err
				}
			}
		}
	case map[string]any:
		if ok = want == "object"; ok {
			props, _ := shape["properties"].(map[string]any)
			required, _ := shape["required"].([]any)
			for _, name := range required {
				if _, there := v[name.(string)]; !there {
					return fmt.Errorf("%s.%s is missing", at, name)
				}
			}
			for _, name := range slices.Sorted(maps.Keys(v)) {
				prop, known := props[name].(map[string]any)
				if !known {
					return fmt.Errorf("%s.%s is not in the schema", at, name)
				}
				if err := fits(v[name], prop, at+"."+name); err != nil {
					return err
				}
			}
		}
	}
	if !ok {
		return fmt.Errorf("%s must be of type %s", at, want)
	}
	if enum, limited := shape["enum"].([]any); limited && !slices.Contains(enum, value) {
		return fmt.Errorf("%s must be one of %v", at, enum)
	}
	return nil
}
