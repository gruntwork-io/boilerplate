package templates_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/pkg/logging"
	"github.com/gruntwork-io/boilerplate/templates"
	"github.com/gruntwork-io/boilerplate/testutil"
	"github.com/gruntwork-io/boilerplate/variables"
)

func TestProcessTemplateRejectsPathOutsideOutputFolder(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		vars map[string]any
		name string
		path string
	}{
		{name: "file one level up", path: "{{ .Name }}.txt", vars: map[string]any{"Name": "../outside"}},
		{name: "file three levels up", path: "{{ .Name }}.txt", vars: map[string]any{"Name": "../../../outside"}},
		{name: "file through nested folder", path: "{{ .Name }}.txt", vars: map[string]any{"Name": "nested/../../outside"}},
		{name: "file in nested template folder", path: "nested/{{ .Name }}.txt", vars: map[string]any{"Name": "../../outside"}},
		{name: "folder renders to parent", path: "{{ .Dir }}/outside.txt", vars: map[string]any{"Dir": ".."}},
		{name: "url encoded plain name", path: "%2e%2e%2foutside.txt"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, templateDir, outputDir := newTemplateLayout(t)
			writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", tc.path: "outside"})

			before := listEntries(t, root)

			err := runTemplate(t, templateDir, outputDir, tc.vars)

			var pathErr templates.PathOutsideOutputFolderErr
			require.ErrorAs(t, err, &pathErr)
			assert.Empty(t, entriesOutside(t, root, outputDir, before))
		})
	}
}

func TestProcessTemplateKeepsPathInsideOutputFolder(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		vars map[string]any
		name string
		path string
		want string
	}{
		{name: "plain file", path: "inside.txt", want: "inside.txt"},
		{name: "file name starts with two dots", path: "..inside.txt", want: "..inside.txt"},
		{name: "file with dot prefix", path: "{{ .Name }}.txt", vars: map[string]any{"Name": "./inside"}, want: "inside.txt"},
		{name: "file through nested folder", path: "{{ .Name }}.txt", vars: map[string]any{"Name": "nested/../inside"}, want: "inside.txt"},
		{name: "absolute file", path: "{{ .Name }}.txt", vars: map[string]any{"Name": "/inside"}, want: "inside.txt"},
		{name: "folder renders to dot", path: "{{ .Dir }}/inside.txt", vars: map[string]any{"Dir": "."}, want: "inside.txt"},
		{name: "folder renders to sub", path: "{{ .Dir }}/inside.txt", vars: map[string]any{"Dir": "sub"}, want: "sub/inside.txt"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, templateDir, outputDir := newTemplateLayout(t)
			writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", tc.path: "inside"})

			before := listEntries(t, root)

			err := runTemplate(t, templateDir, outputDir, tc.vars)
			require.NoError(t, err)

			content, err := os.ReadFile(filepath.Join(outputDir, filepath.FromSlash(tc.want)))
			require.NoError(t, err)
			assert.Equal(t, "inside", string(content))
			assert.Empty(t, entriesOutside(t, root, outputDir, before))
		})
	}
}

func TestProcessTemplateRejectsDependencyPathOutsideOutputFolder(t *testing.T) {
	t.Parallel()

	root, templateDir, outputDir := newTemplateLayout(t)
	writeFiles(t, templateDir, map[string]string{
		"boilerplate.yml": "dependencies:\n  - name: dep\n    template-url: ../dep\n    output-folder: ./sub\n",
	})
	writeFiles(t, filepath.Join(root, "dep"), map[string]string{"boilerplate.yml": "", "{{ .Name }}.txt": "outside"})

	before := listEntries(t, root)

	err := runTemplate(t, templateDir, outputDir, map[string]any{"Name": "../outside"})

	var pathErr templates.PathOutsideOutputFolderErr
	require.ErrorAs(t, err, &pathErr)
	assert.Empty(t, entriesOutside(t, root, outputDir, before))
}

func newTemplateLayout(t *testing.T) (string, string, string) {
	t.Helper()

	root := t.TempDir()
	templateDir := filepath.Join(root, "template")
	outputDir := filepath.Join(root, "a", "b", "output")

	require.NoError(t, os.MkdirAll(templateDir, 0o755))
	require.NoError(t, os.MkdirAll(outputDir, 0o755))

	return root, templateDir, outputDir
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

func runTemplate(t *testing.T, templateDir, outputDir string, vars map[string]any) error {
	t.Helper()

	opts := testutil.CreateTestOptionsWithOutput(templateDir, outputDir)
	opts.Vars = vars

	_, err := templates.ProcessTemplateWithContext(t.Context(), logging.Discard(), opts, opts, &variables.Dependency{})

	return err
}

func listEntries(t *testing.T, root string) []string {
	t.Helper()

	var entries []string

	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		entries = append(entries, path)

		return nil
	})
	require.NoError(t, err)

	return entries
}

func entriesOutside(t *testing.T, root, outputDir string, before []string) []string {
	t.Helper()

	var outside []string

	for _, entry := range listEntries(t, root) {
		if slices.Contains(before, entry) || strings.HasPrefix(entry, outputDir+string(filepath.Separator)) {
			continue
		}

		outside = append(outside, entry)
	}

	return outside
}
