package inputs_test

import (
	"os"
	"path"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/inputs"
	"github.com/gruntwork-io/boilerplate/options"
	"github.com/gruntwork-io/boilerplate/pkg/logging"
)

// The expected paths in this file are the ones the CLI writes for the same
// templates with Ratio: 1000000.0, Version: 1234567.5 and Build: 1234567.5.

// declaredTypePathsConfig declares each type that changes how a number prints
// in a path. Build has no type.
const declaredTypePathsConfig = `variables:
  - name: Ratio
    type: float
  - name: Version
    type: string
  - name: Build
`

// declaredTypePathsVars returns the values as they decode from JavaScript,
// which writes the float 1000000.0 as 1000000.
func declaredTypePathsVars() map[string]any {
	return map[string]any{"Ratio": 1000000, "Version": 1234567.5, "Build": 1234567.5}
}

func TestFromFS_FileNamesUseDeclaredTypes(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"root/boilerplate.yml":            {Data: []byte(declaredTypePathsConfig)},
		"root/ratio-{{ .Ratio }}.txt":     {Data: []byte("text")},
		"root/version-{{ .Version }}.txt": {Data: []byte("text")},
		"root/build-{{ .Build }}.txt":     {Data: []byte("text")},
	}

	result, err := inputs.FromFS(t.Context(), fsys, "root", declaredTypePathsVars())
	require.NoError(t, err)

	assert.Equal(t, map[string]string{
		"ratio-1e+06.txt":       "root/ratio-{{ .Ratio }}.txt",
		"version-1234567.5.txt": "root/version-{{ .Version }}.txt",
		"build-1234567.5.txt":   "root/build-{{ .Build }}.txt",
	}, result.Sources)
}

// A dependency inherits the caller's number, not the string that the parent's
// own files see, so 1234567.5 prints as a float64 here.
func TestFromFS_FileNamesInDependencyUseInheritedNumbers(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"root/boilerplate.yml": {Data: []byte(declaredTypePathsConfig + `dependencies:
  - name: child
    template-url: ../child
    output-folder: child
`)},
		"child/boilerplate.yml":            {Data: []byte("variables: []\n")},
		"child/ratio-{{ .Ratio }}.txt":     {Data: []byte("text")},
		"child/version-{{ .Version }}.txt": {Data: []byte("text")},
		"child/build-{{ .Build }}.txt":     {Data: []byte("text")},
	}

	result, err := inputs.FromFS(t.Context(), fsys, "root", declaredTypePathsVars())
	require.NoError(t, err)

	assert.Equal(t, map[string]string{
		"child/ratio-1e+06.txt":           "child/ratio-{{ .Ratio }}.txt",
		"child/version-1.2345675e+06.txt": "child/version-{{ .Version }}.txt",
		"child/build-1.2345675e+06.txt":   "child/build-{{ .Build }}.txt",
	}, result.Sources)
}

// Ratio goes through printf because the CLI fails on a template folder with a +
// in its path, such as ratio-1e+06.
func TestBundleFromOptions_DependencyPathsUseDeclaredTypes(t *testing.T) {
	t.Parallel()

	templates := t.TempDir()
	require.NoError(t, os.CopyFS(templates, fstest.MapFS{
		"root/boilerplate.yml": {Data: []byte(declaredTypePathsConfig + `dependencies:
  - name: ratio
    template-url: '../ratio-{{ printf "%.1f" .Ratio }}'
    output-folder: 'ratio/{{ printf "%.1f" .Ratio }}'
  - name: version
    template-url: "../version-{{ .Version }}"
    output-folder: "version/{{ .Version }}"
  - name: build
    template-url: "../build-{{ .Build }}"
    output-folder: "build/{{ .Build }}"
`)},
		"ratio-1000000.0/boilerplate.yml":   {Data: []byte("variables: []\n")},
		"ratio-1000000.0/main.txt":          {Data: []byte("text")},
		"version-1234567.5/boilerplate.yml": {Data: []byte("variables: []\n")},
		"version-1234567.5/main.txt":        {Data: []byte("text")},
		"build-1234567.5/boilerplate.yml":   {Data: []byte("variables: []\n")},
		"build-1234567.5/main.txt":          {Data: []byte("text")},
	}))

	bundle, _, err := inputs.BundleFromOptions(t.Context(), logging.Discard(), &options.BoilerplateOptions{
		TemplateFolder: filepath.Join(templates, "root"),
		Vars:           declaredTypePathsVars(),
	})
	require.NoError(t, err)

	dependencies := bundle.Dependencies["."]
	outputs := make([]string, 0, len(dependencies))

	for _, dep := range dependencies {
		assert.Contains(t, bundle.Files, path.Join(dep.BundlePath, "main.txt"))

		outputs = append(outputs, path.Join(dep.OutputFolder, "main.txt"))
	}

	assert.Equal(t, []string{
		"ratio/1000000.0/main.txt",
		"version/1234567.5/main.txt",
		"build/1234567.5/main.txt",
	}, outputs)
}

// The CLI uses dev here too. It hands a dependency the caller's false, not the
// string "false" that the root's own files see, which is true in an if. The path
// ends in the value too, so it names no folder if nothing is inherited.
func TestBundleFromOptions_NestedDependencyPathUsesInheritedBool(t *testing.T) {
	t.Parallel()

	templates := t.TempDir()
	require.NoError(t, os.CopyFS(templates, fstest.MapFS{
		"root/boilerplate.yml": {Data: []byte(`variables:
  - name: Ver
    type: string
dependencies:
  - name: child
    template-url: ../child
    output-folder: child
`)},
		"child/boilerplate.yml": {Data: []byte(`dependencies:
  - name: env
    template-url: "../{{ if .Ver }}prod{{ else }}dev{{ end }}-{{ .Ver }}"
    output-folder: env
`)},
		"prod-false/boilerplate.yml": {Data: []byte("variables: []\n")},
		"prod-false/main.txt":        {Data: []byte("prod")},
		"dev-false/boilerplate.yml":  {Data: []byte("variables: []\n")},
		"dev-false/main.txt":         {Data: []byte("dev")},
	}))

	bundle, _, err := inputs.BundleFromOptions(t.Context(), logging.Discard(), &options.BoilerplateOptions{
		TemplateFolder: filepath.Join(templates, "root"),
		Vars:           map[string]any{"Ver": false},
	})
	require.NoError(t, err)

	require.Len(t, bundle.Dependencies["."], 1)
	child := bundle.Dependencies["."][0]

	require.Len(t, bundle.Dependencies[child.BundlePath], 1)
	env := bundle.Dependencies[child.BundlePath][0]

	assert.Equal(t, "dev", bundle.Files[path.Join(env.BundlePath, "main.txt")])
}
