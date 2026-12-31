package jsonvars_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/cmd/wasm/internal/jsonvars"
)

func TestDecodeNumbers(t *testing.T) {
	t.Parallel()

	// A float64 can't hold 2^53+1 or MaxInt64+2. It can't hold MaxInt64 or
	// MaxUint64 either, but arm64 saturates when it converts the rounded float64
	// back to an integer, which gives the right number.
	testCases := []struct {
		want    any
		name    string
		literal string
	}{
		{name: "zero", literal: "0", want: 0},
		{name: "negative zero", literal: "-0", want: 0},
		{name: "whole", literal: "1000000", want: 1000000},
		{name: "2^53+1", literal: "9007199254740993", want: 9007199254740993},
		{name: "MaxInt64", literal: "9223372036854775807", want: math.MaxInt64},
		{name: "MaxInt64+1", literal: "9223372036854775808", want: uint64(math.MaxInt64 + 1)},
		{name: "MaxInt64+2", literal: "9223372036854775809", want: uint64(math.MaxInt64 + 2)},
		{name: "MaxUint64", literal: "18446744073709551615", want: uint64(math.MaxUint64)},
		{name: "MaxUint64+1", literal: "18446744073709551616", want: float64(math.MaxUint64 + 1)},
		{name: "MinInt64", literal: "-9223372036854775808", want: math.MinInt64},
		{name: "MinInt64-1", literal: "-9223372036854775809", want: float64(math.MinInt64 - 1)},
		{name: "fraction", literal: "5.5", want: 5.5},
		{name: "zero fraction", literal: "5.0", want: 5.0},
		{name: "exponent", literal: "1e6", want: 1e6},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			varsJSON := fmt.Sprintf(`{"Top": %[1]s, "List": [%[1]s], "Map": {"Key": %[1]s}, "MapInList": [{"Key": %[1]s}]}`, tc.literal)

			got, err := jsonvars.Decode(varsJSON)
			require.NoError(t, err)

			// Equal tells int, uint64 and float64 apart, so this checks each number's type too.
			assert.Equal(t, map[string]any{
				"Top":       tc.want,
				"List":      []any{tc.want},
				"Map":       map[string]any{"Key": tc.want},
				"MapInList": []any{map[string]any{"Key": tc.want}},
			}, got)
		})
	}
}

func TestDecodeRejects(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		varsJSON string
	}{
		{name: "trailing text", varsJSON: `{"V": 5} x`},
		{name: "second object", varsJSON: `{"V": 5} {"V": 6}`},
		{name: "list", varsJSON: `[5]`},
		{name: "number", varsJSON: `5`},
		{name: "string", varsJSON: `"V"`},
		{name: "number above the float64 range", varsJSON: `{"V": 1e400}`},
		{name: "nested number above the float64 range", varsJSON: `{"V": [{"Key": 1e400}]}`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := jsonvars.Decode(tc.varsJSON)
			require.Error(t, err)
		})
	}
}

func TestDecodeNull(t *testing.T) {
	t.Parallel()

	got, err := jsonvars.Decode("null")
	require.NoError(t, err)
	assert.Nil(t, got)
}
