package codexrpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// fence is what models like to put around an answer. Nothing else may be there.
var fence = regexp.MustCompile("(?s)^```(?i:json)?[ \t]*\r?\n(.*)```$")

// answerIn checks what the model said against the schema, for when the model server does not. All of it
// has to be the answer: with a word before or after, it may be a quote of what a stranger wrote to look
// like an answer, which the model goes on to disagree with.
func answerIn(text string, shape map[string]any) (json.RawMessage, error) {
	text = strings.TrimSpace(text)
	if inside := fence.FindStringSubmatch(text); inside != nil {
		text = strings.TrimSpace(inside[1])
	}
	var all json.RawMessage
	if err := json.Unmarshal([]byte(text), &all); err != nil {
		return nil, fmt.Errorf("all of it must be one JSON value: %w", err)
	}
	var value any
	exact := json.NewDecoder(strings.NewReader(text))
	exact.UseNumber() // as a float64, a number too large or not quite whole may look fine
	if err := exact.Decode(&value); err != nil {
		return nil, err
	}
	if err := fits(value, shape, "answer"); err != nil {
		return nil, err
	}
	return all, nil
}

// readSchema refuses a schema with anything that fits does not check, so that nobody relies on such
// a rule. The model cannot make up for a wrong schema, so this comes before it is asked.
func readSchema(schema json.RawMessage) (map[string]any, error) {
	var shape map[string]any
	if err := json.Unmarshal(schema, &shape); err != nil {
		return nil, fmt.Errorf("the schema: %w", err)
	}
	if err := checkable(shape, "answer"); err != nil {
		return nil, fmt.Errorf("the schema: %w", err)
	}
	return shape, nil
}

func checkable(schema any, at string) error {
	shape, ok := schema.(map[string]any)
	if !ok {
		return fmt.Errorf("%s has no schema", at)
	}
	rules := []string{"description", "type", "enum"}
	if either, there := shape["anyOf"]; there {
		rules = []string{"description", "anyOf"}
		all, _ := either.([]any)
		if len(all) == 0 {
			return fmt.Errorf("%s: anyOf must be a list of schemas", at)
		}
		for _, one := range all {
			if err := checkable(one, at); err != nil {
				return err
			}
		}
	} else {
		switch shape["type"] {
		case "null", "boolean", "string", "number", "integer":
		case "array":
			rules = append(rules, "items")
			if err := checkable(shape["items"], at+"[]"); err != nil {
				return err
			}
		case "object":
			rules = append(rules, "properties", "required", "additionalProperties")
			props, ok := shape["properties"].(map[string]any)
			if !ok {
				return fmt.Errorf("%s: properties must be an object", at)
			}
			for _, name := range slices.Sorted(maps.Keys(props)) {
				if err := checkable(props[name], at+"."+name); err != nil {
					return err
				}
			}
			if required, there := shape["required"]; there {
				names, ok := required.([]any)
				if !ok || slices.ContainsFunc(names, func(name any) bool { _, ok := name.(string); return !ok }) {
					return fmt.Errorf("%s: required must be a list of names", at)
				}
			}
			if more, there := shape["additionalProperties"]; there && more != true && more != false {
				return fmt.Errorf("%s: additionalProperties must be true or false", at)
			}
		default:
			return fmt.Errorf("%s: the type %v is not supported", at, shape["type"])
		}
	}
	if enum, there := shape["enum"]; there {
		values, ok := enum.([]any)
		if !ok || slices.ContainsFunc(values, func(v any) bool { return v != nil && !reflect.TypeOf(v).Comparable() }) {
			return fmt.Errorf("%s: enum must be a list of plain values", at)
		}
	}
	for _, rule := range slices.Sorted(maps.Keys(shape)) {
		if !slices.Contains(rules, rule) {
			return fmt.Errorf("%s: the rule %q is not supported here", at, rule)
		}
	}
	return nil
}

// fits checks a value against a schema that readSchema accepted. A property that the schema does not
// name is refused unless additionalProperties is true.
func fits(value any, shape map[string]any, at string) error {
	if either, ok := shape["anyOf"].([]any); ok {
		var errs []error
		for _, one := range either {
			err := fits(value, one.(map[string]any), at)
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
	case json.Number:
		number, err := strconv.ParseFloat(v.String(), 64)
		value = number         // as in the enum
		if want == "integer" { // written so that it can be read into an int: 3.0 and 2e1 cannot
			_, err = strconv.Atoi(v.String())
		}
		if ok = want == "number" || want == "integer"; ok && err != nil {
			return fmt.Errorf("%s must be of type %s, in plain digits and not too large", at, want)
		}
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
				if !known && shape["additionalProperties"] == true {
					continue
				}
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
