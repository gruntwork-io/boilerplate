//go:build windows

package integrationtests_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/options"
)

const (
	// rootedPath names no drive, so Windows puts it on the current one.
	rootedPath = `\boilerplate-output-root-test`
	// uncPath is on a server that can't exist, because RFC 2606 reserves .invalid.
	uncPath = `\\boilerplate-test.invalid\share\outside`
)

func TestOutputRootRefusesWindowsOutputFolder(t *testing.T) {
	t.Parallel()

	drivePath := filepath.Join(t.TempDir(), "outside")

	testCases := []struct {
		name         string
		outputFolder string
	}{
		{name: "drive path", outputFolder: drivePath},
		{name: "path starting with a backslash", outputFolder: rootedPath},
		{name: "UNC path", outputFolder: uncPath},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			templateDir := filepath.Join(dir, "template")

			writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "file.txt": "outside"})

			before := readTree(t, dir)

			err := runCLI("--template-url", templateDir, "--output-root", filepath.Join(dir, "root"), "--output-folder", tc.outputFolder)

			var outsideErr options.OutsideOutputRootErr
			require.ErrorAs(t, err, &outsideErr)
			assert.Equal(t, before, readTree(t, dir))
			assert.NoDirExists(t, drivePath)
			assert.NoDirExists(t, rootedPath)
		})
	}
}

func TestOutputRootRefusesWindowsDependencyOutputFolder(t *testing.T) {
	t.Parallel()

	drivePath := filepath.Join(t.TempDir(), "outside")

	testCases := []struct {
		name         string
		outputFolder string
	}{
		// Boilerplate puts a drive path below the parent's output folder, where Windows doesn't allow its colon.
		{name: "drive path", outputFolder: drivePath},
		{name: "path starting with a slash", outputFolder: filepath.ToSlash(rootedPath)},
		{name: "UNC path with slashes", outputFolder: filepath.ToSlash(uncPath)},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rootDir, err := runWithDependency(t, tc.outputFolder)

			var outsideErr options.OutsideOutputRootErr
			require.ErrorAs(t, err, &outsideErr)
			assert.Equal(t, rootDir, outsideErr.Root)
			assert.NoDirExists(t, drivePath)
			assert.NoDirExists(t, rootedPath)
		})
	}
}

// Boilerplate takes only a leading slash as absolute in a dependency's output folder. Paths that start with a backslash
// end up below the parent's output folder, so there's nothing to refuse.
func TestOutputRootKeepsWindowsDependencyOutputFolderInside(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name         string
		outputFolder string
	}{
		{name: "path starting with a backslash", outputFolder: rootedPath},
		{name: "UNC path with backslashes", outputFolder: uncPath},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rootDir, err := runWithDependency(t, tc.outputFolder)
			require.NoError(t, err)
			assert.FileExists(t, filepath.Join(rootDir, tc.outputFolder, "file.txt"))
			assert.NoDirExists(t, rootedPath)
		})
	}
}

// runWithDependency renders a template whose one dependency has the given output folder. The output root, which it
// returns, is also the template's output folder.
func runWithDependency(t *testing.T, outputFolder string) (string, error) {
	t.Helper()

	dir := t.TempDir()
	rootDir := filepath.Join(dir, "root")

	writeFiles(t, dir, map[string]string{
		"template/boilerplate.yml": fmt.Sprintf("dependencies:\n  - name: dep\n    template-url: ../dep\n    output-folder: '%s'\n", outputFolder),
		"dep/boilerplate.yml":      "",
		"dep/file.txt":             "dependency",
	})

	return rootDir, runCLI("--template-url", filepath.Join(dir, "template"), "--output-root", rootDir, "--output-folder", rootDir)
}
