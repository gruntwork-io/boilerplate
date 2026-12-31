// Package jsonvars decodes the template variables that JavaScript callers send
// to the WASM handlers as JSON.
package jsonvars

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Decode parses varsJSON, a JSON object, into a map. It rejects what
// json.Unmarshal rejects, with the same error, and gives a nil map for null.
//
// At every depth, a number written without a fraction or an exponent becomes
// an int, a uint64 if it's above the int range, or a float64 if it fits
// neither. Any other number becomes a float64, so 5.0 and 1e6 stay floats.
// yaml.v3 gives the same text the same type, and the CLI reads its var files
// with it, so a template sees the same values in both.
func Decode(varsJSON string) (map[string]any, error) {
	// Two passes, because a Decoder with UseNumber accepts trailing data and 1e400, which Unmarshal rejects.
	var checked map[string]any
	if err := json.Unmarshal([]byte(varsJSON), &checked); err != nil {
		return nil, err
	}

	decoder := json.NewDecoder(strings.NewReader(varsJSON))
	decoder.UseNumber()

	var variables map[string]any
	if err := decoder.Decode(&variables); err != nil {
		return nil, err
	}

	for name, value := range variables {
		variables[name] = convertNumbers(value)
	}

	return variables, nil
}

// convertNumbers replaces every json.Number in value, changing maps and slices
// in place.
func convertNumbers(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, element := range typed {
			typed[key] = convertNumbers(element)
		}
	case []any:
		for i, element := range typed {
			typed[i] = convertNumbers(element)
		}
	case json.Number:
		return convertNumber(typed.String())
	}

	return value
}

func convertNumber(literal string) any {
	if number, err := strconv.Atoi(literal); err == nil {
		return number
	}

	if number, err := strconv.ParseUint(literal, 10, 64); err == nil {
		return number
	}

	// The error is always nil: Unmarshal has already parsed this literal as a float64.
	number, _ := strconv.ParseFloat(literal, 64)

	return number
}
