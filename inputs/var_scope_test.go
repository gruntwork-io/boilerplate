package inputs //nolint:testpackage // reuses renderFile from render_file_test.go

import (
	"math"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RenderFilesFromFS passes one map to many renders, so a number that one render
// converts in place would reach the next render already converted.
func TestRenderFileFromFS_CallerVarsUnchanged(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables:
  - name: Price
    type: float
  - name: Region
    default: us-east-1
`)},
		"out.txt": &fstest.MapFile{Data: []byte(`{{ printf "%.1f %.1f" .Price .inputs.Price }} {{ .Region }}`)},
	}

	vars := map[string]any{"Price": 5, "inputs": map[string]any{"Price": 5}}

	got, err := renderFile(t, fsys, "out.txt", vars)
	require.NoError(t, err)
	require.Equal(t, "5.0 5.0 us-east-1", got, "the render has to convert both numbers for this test to mean anything")

	assert.Equal(t, map[string]any{"Price": 5, "inputs": map[string]any{"Price": 5}}, vars)
}

// The CLI rejects this value for a string variable. The WASM has always rendered
// it, so it keeps rendering it, as it does any value of the wrong type that it
// rendered before.
func TestRenderFileFromFS_NumberAboveMaxInt64IsStringForStringVariable(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		declaration string
	}{
		{name: "type string", declaration: "{name: AccountID, type: string}"},
		{name: "no type", declaration: "{name: AccountID}"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{
				"boilerplate.yml": &fstest.MapFile{Data: []byte("variables: [" + testCase.declaration + "]")},
				// A number prints the same digits as a string with {{ .AccountID }},
				// but not with %s.
				"out.txt": &fstest.MapFile{Data: []byte(`{{ printf "%s" .AccountID }}`)},
			}

			got, err := renderFile(t, fsys, "out.txt", map[string]any{"AccountID": uint64(math.MaxInt64) + 1})
			require.NoError(t, err)
			assert.Equal(t, "9223372036854775808", got)
		})
	}
}

// The CLI hands the dependency the string "5" and parses it as the float that
// the dependency declares. It gives 5.0 for the same dependency in a folder
// beside the root. Below the root, as here, it also renders out.txt as a file of
// the root, which has no Z, and fails.
func TestRenderFileFromFS_FloatByReferenceFromStringVariable(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables:
  - name: X
    type: string
dependencies:
  - name: child
    template-url: ./child
    output-folder: child
    variables:
      - name: Z
        reference: X
`)},
		"child/boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables:
  - name: Z
    type: float
`)},
		"child/out.txt": &fstest.MapFile{Data: []byte(`{{ printf "%.1f" .Z }}`)},
	}

	got, err := renderFile(t, fsys, "child/out.txt", map[string]any{"X": 5})
	require.NoError(t, err)
	assert.Equal(t, "5.0", got)
}
