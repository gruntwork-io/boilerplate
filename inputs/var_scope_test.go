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

// The CLI hands every dependency the caller's own number, however often a
// template on the way redeclares the name. The expected texts are the CLI's for
// the same templates in folders beside the root.
func TestRenderFileFromFS_RedeclaredIntStaysIntForDependencies(t *testing.T) {
	t.Parallel()

	const floatEntry = "{name: X, type: float, reference: X}"

	testCases := []struct {
		name string
		// child and grandchild are the variables blocks of the two templates
		// below the root.
		child      string
		grandchild string
		// toGrandchild and toLeaf are the variables blocks of the dependencies
		// on those names.
		toGrandchild string
		toLeaf       string
	}{
		{name: "redeclared as string", child: "{name: X, type: string}", toGrandchild: floatEntry},
		{name: "redeclared with no type", child: "{name: X}", toGrandchild: floatEntry},
		{name: "no entry", child: "{name: X, type: string}"},
		{name: "int entry", child: "{name: X, type: string}", toGrandchild: "{name: X, type: int, reference: X}"},
		{name: "float entry one dependency later", child: "{name: X, type: string}", toLeaf: floatEntry},
		{name: "int entry before the float entry", child: "{name: X, type: string}", toGrandchild: "{name: X, type: int, reference: X}", toLeaf: floatEntry},
		{name: "redeclared as string twice", child: "{name: X, type: string}", grandchild: "{name: X, type: string}", toLeaf: floatEntry},
		{name: "float entry before the second redeclaration", child: "{name: X, type: string}", toGrandchild: floatEntry, grandchild: "{name: X, type: string}", toLeaf: floatEntry},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{
				"boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables:
  - name: X
    type: int
dependencies:
  - name: child
    template-url: ./child
    output-folder: child
`)},
				"child/boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables: [` + testCase.child + `]
dependencies:
  - name: grandchild
    template-url: ./grandchild
    output-folder: grandchild
    variables: [` + testCase.toGrandchild + `]
`)},
				"child/grandchild/boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables: [` + testCase.grandchild + `]
dependencies:
  - name: leaf
    template-url: ./leaf
    output-folder: leaf
    variables: [` + testCase.toLeaf + `]
`)},
				"child/grandchild/leaf/boilerplate.yml": &fstest.MapFile{Data: []byte("variables: []")},
				"child/grandchild/leaf/out.txt":         &fstest.MapFile{Data: []byte(`{{ .X }} {{ printf "%03d" .X }} {{ eq .X 5 }}`)},
			}

			for value, expected := range map[int]string{5: "5 005 true", 1000000: "1000000 1000000 false"} {
				got, err := renderFile(t, fsys, "child/grandchild/leaf/out.txt", map[string]any{"X": value})
				require.NoError(t, err)
				assert.Equal(t, expected, got, "X is %d", value)
			}
		})
	}
}

// A reference under another name gives the string that the referring template
// sees, and the CLI hands that string on to every dependency below, even when
// the caller's number was an int further up.
func TestRenderFileFromFS_RedeclaredIntIsStringByReference(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables:
  - name: X
    type: int
dependencies:
  - name: child
    template-url: ./child
    output-folder: child
`)},
		"child/boilerplate.yml": &fstest.MapFile{Data: []byte(`
variables:
  - name: X
    type: string
dependencies:
  - name: grandchild
    template-url: ./grandchild
    output-folder: grandchild
    variables:
      - name: Z
        reference: X
`)},
		"child/grandchild/boilerplate.yml": &fstest.MapFile{Data: []byte(`
dependencies:
  - name: leaf
    template-url: ./leaf
    output-folder: leaf
`)},
		"child/grandchild/leaf/boilerplate.yml": &fstest.MapFile{Data: []byte("variables: []")},
		"child/grandchild/leaf/out.txt":         &fstest.MapFile{Data: []byte(`{{ printf "%s" .Z }}`)},
	}

	got, err := renderFile(t, fsys, "child/grandchild/leaf/out.txt", map[string]any{"X": 5})
	require.NoError(t, err)
	assert.Equal(t, "5", got)
}
