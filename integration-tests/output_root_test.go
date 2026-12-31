package integrationtests_test

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/cli"
	"github.com/gruntwork-io/boilerplate/internal/fileutil"
	"github.com/gruntwork-io/boilerplate/manifest"
	"github.com/gruntwork-io/boilerplate/options"
)

// The configs below create a file named shell-ran when the variable is rendered, and one named hook-ran when the hook
// runs. The commands succeed if the file is already there.
const (
	markerConfigUnix = `
variables:
  - name: Marker
    default: '{{ shell "touch" "shell-ran" }}'
hooks:
  before:
    - command: touch
      args: ["hook-ran"]
`
	markerConfigWindows = `
variables:
  - name: Marker
    default: '{{ shell "cmd" "/c" "echo" "ran>shell-ran" }}'
hooks:
  before:
    - command: cmd
      args: ["/c", "echo", "ran>hook-ran"]
`
)

func TestOutputRootRefusesOutputOutside(t *testing.T) {
	t.Parallel()

	markerConfig := markerConfigUnix
	if runtime.GOOS == "windows" {
		markerConfig = markerConfigWindows
	}

	testCases := []struct {
		name         string
		outputFolder string
		manifestFile string
		refused      string
	}{
		{name: "output folder through ..", outputFolder: "root/../outside", refused: "outside"},
		{name: "absolute output folder", outputFolder: "outside", refused: "outside"},
		{name: "parent of the root", outputFolder: "root/..", refused: "."},
		{name: "manifest file", outputFolder: "root/output", manifestFile: "outside.json", refused: "outside.json"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			templateDir := filepath.Join(dir, "template")
			rootDir := filepath.Join(dir, "root")

			writeFiles(t, templateDir, map[string]string{"boilerplate.yml": markerConfig, "file.txt": "inside"})

			before := readTree(t, dir)

			// filepath.Join would resolve the .. in the path.
			args := []string{"--template-url", templateDir, "--output-root", rootDir, "--output-folder", dir + "/" + tc.outputFolder}
			if tc.manifestFile != "" {
				args = append(args, "--manifest-file", dir+"/"+tc.manifestFile)
			}

			err := runCLI(args...)

			var outsideErr options.OutsideOutputRootErr
			require.ErrorAs(t, err, &outsideErr)
			assert.Equal(t, filepath.Join(dir, tc.refused), outsideErr.Path)
			assert.Equal(t, rootDir, outsideErr.Root)
			assert.Equal(t, templateDir, outsideErr.Template)
			assert.Equal(t, before, readTree(t, dir), "a refused run creates nothing, and runs no hook or shell command")

			// The same template inside the root does run both commands, so the refused run would have shown them.
			outputDir := filepath.Join(rootDir, "output")
			err = runCLI("--template-url", templateDir, "--output-root", rootDir, "--output-folder", outputDir)
			require.NoError(t, err)
			assert.FileExists(t, filepath.Join(outputDir, "file.txt"))
			assert.FileExists(t, filepath.Join(templateDir, "hook-ran"))
			// The shell helper runs a variable's command in the folder that holds the template folder.
			assert.FileExists(t, filepath.Join(dir, "shell-ran"))
		})
	}
}

func TestOutputRootCannotBeEmpty(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")

	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "file.txt": "inside"})

	before := readTree(t, dir)

	err := runCLI("--template-url", templateDir, "--output-root", "", "--output-folder", filepath.Join(dir, "output"))
	require.ErrorIs(t, err, options.ErrOutputRootOptionCannotBeEmpty)
	assert.Equal(t, before, readTree(t, dir))
}

func TestOutputRootRefusesDependencyBeforeReadingItsTemplate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")
	rootDir := filepath.Join(dir, "root")

	// There is no repository at file:///missing, so a run that fetches or reads the template before it checks the output
	// folder gives another error.
	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": `
dependencies:
  - name: outside
    template-url: git::file:///missing
    output-folder: ../outside
`})

	err := runCLI("--template-url", templateDir, "--output-root", rootDir, "--output-folder", rootDir)

	var outsideErr options.OutsideOutputRootErr
	require.ErrorAs(t, err, &outsideErr)
	assert.Equal(t, filepath.Join(dir, "outside"), outsideErr.Path)
	assert.Equal(t, rootDir, outsideErr.Root)
	assert.Equal(t, templateDir, outsideErr.Template)
	assert.NoDirExists(t, filepath.Join(dir, "outside"))
}

func TestOutputRootRefusalHalfwayWritesNoManifest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rootDir := filepath.Join(dir, "root")

	writeFiles(t, dir, map[string]string{
		"template/boilerplate.yml": `
dependencies:
  - name: inside
    template-url: ../dep
    output-folder: ./inside
  - name: outside
    template-url: ../dep
    output-folder: ../outside
`,
		"dep/boilerplate.yml": "",
		"dep/file.txt":        "inside",
	})

	err := runCLI("--template-url", filepath.Join(dir, "template"), "--output-root", rootDir, "--output-folder", rootDir, "--manifest")

	var outsideErr options.OutsideOutputRootErr
	require.ErrorAs(t, err, &outsideErr)
	assert.Equal(t, filepath.Join(dir, "outside"), outsideErr.Path)
	assert.NoDirExists(t, filepath.Join(dir, "outside"))
	assert.FileExists(t, filepath.Join(rootDir, "inside", "file.txt"))
	assert.NoFileExists(t, filepath.Join(rootDir, manifest.DefaultManifestFilename))
}

func TestOutputRootRefusesManifestLinkBeforeRun(t *testing.T) {
	t.Parallel()

	markerConfig := markerConfigUnix
	if runtime.GOOS == "windows" {
		markerConfig = markerConfigWindows
	}

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")
	rootDir := filepath.Join(dir, "root")
	manifestLink := filepath.Join(rootDir, manifest.DefaultManifestFilename)

	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": markerConfig, "file.txt": "inside"})
	require.NoError(t, os.Mkdir(rootDir, 0o755))

	err := os.Symlink(filepath.Join("..", "outside.yaml"), manifestLink)
	if err != nil && runtime.GOOS == "windows" {
		t.Skipf("skipping because Windows didn't create a symlink: %v", err)
	}

	require.NoError(t, err)

	err = runCLI("--template-url", templateDir, "--output-root", rootDir, "--output-folder", rootDir, "--manifest")

	var outsideErr options.OutsideOutputRootErr
	require.ErrorAs(t, err, &outsideErr)
	assert.Equal(t, manifestLink, outsideErr.Path)
	assert.Equal(t, rootDir, outsideErr.Root)
	assert.Equal(t, templateDir, outsideErr.Template)
	assert.NoFileExists(t, filepath.Join(dir, "outside.yaml"))
	// The write of the manifest gives the same error, but only after the hook has run and the file is rendered.
	assert.NoFileExists(t, filepath.Join(templateDir, "hook-ran"))
	// Rendering the variables would have run their shell command.
	assert.NoFileExists(t, filepath.Join(dir, "shell-ran"))
	assert.NoFileExists(t, filepath.Join(rootDir, "file.txt"))
}

func TestOutputRootRefusesManifestLinkMadeDuringRun(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("skipping because Windows has no ln command")
	}

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")
	rootDir := filepath.Join(dir, "root")

	// An after hook runs once the files are rendered and before the manifest is written, so only the write can see the link.
	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": `
hooks:
  after:
    - command: ln
      args: ["-s", "../outside.yaml", "{{ outputFolder }}/` + manifest.DefaultManifestFilename + `"]
`})

	err := runCLI("--template-url", templateDir, "--output-root", rootDir, "--output-folder", rootDir, "--manifest")

	var outsideErr options.OutsideOutputRootErr
	require.ErrorAs(t, err, &outsideErr)
	assert.Equal(t, filepath.Join(rootDir, manifest.DefaultManifestFilename), outsideErr.Path)
	assert.Equal(t, rootDir, outsideErr.Root)
	assert.Equal(t, templateDir, outsideErr.Template)
	assert.NoFileExists(t, filepath.Join(dir, "outside.yaml"))
}

func TestOutputRootAboveOutputFolderWritesManifest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")
	rootDir := filepath.Join(dir, "root")
	outputDir := filepath.Join(rootDir, "nested", "output")

	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "file.txt": "inside"})

	err := runCLI("--template-url", templateDir, "--output-root", rootDir, "--output-folder", outputDir, "--manifest")
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(outputDir, "file.txt"))
	assert.FileExists(t, filepath.Join(outputDir, manifest.DefaultManifestFilename))
}

func TestNoOutputRootKeepsExecutableBit(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("skipping because Windows has no executable bit")
	}

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")
	outputDir := filepath.Join(dir, "output")

	writeFiles(t, templateDir, map[string]string{
		"boilerplate.yml": "",
		"rendered.sh":     "#!/bin/sh\n# {{ \"rendered\" }}\n",
		// The NUL byte makes boilerplate copy the file. Rendering it would fail, because the {{ is never closed.
		"copied.bin": "\x00{{",
	})

	executables := []string{"rendered.sh", "copied.bin"}
	for _, name := range executables {
		require.NoError(t, os.Chmod(filepath.Join(templateDir, name), 0o755))
	}

	require.NoError(t, runCLI("--template-url", templateDir, "--output-folder", outputDir))

	rendered, err := os.ReadFile(filepath.Join(outputDir, "rendered.sh"))
	require.NoError(t, err)
	assert.Contains(t, string(rendered), "# rendered")

	for _, name := range executables {
		info, err := os.Stat(filepath.Join(outputDir, name))
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&0o100, "the owner can't execute %s, which has mode %s", name, info.Mode())
	}
}

func TestOutputRootKeepsExampleOutput(t *testing.T) {
	t.Parallel()

	examplesBasePath := "../examples/for-learning-and-testing"
	examplesVarFilesBasePath := "../test-fixtures/examples-var-files"

	// TestSpecialFileNames renames the same files. Windows doesn't allow the new names, so the repo can't hold them.
	renames := map[string]struct{ from, to string }{
		"kebab-case-bug-unix": {from: "template.txt", to: "{{ .Name | kebabcase }}"},
		"tofu-test-unix":      {from: "template_test.go", to: "{{ .ModuleName | snakecase }}_test.go"},
	}

	examples, err := os.ReadDir(examplesBasePath)
	require.NoError(t, err)

	for _, example := range examples {
		name := example.Name()

		// This is the one example that TestWindowsExamples renders.
		if runtime.GOOS == "windows" && name != "dependencies" {
			continue
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			templateFolder := path.Join(examplesBasePath, name)
			varFile := path.Join(examplesVarFilesBasePath, name, "vars.yml")

			if !fileutil.PathExists(varFile) {
				t.Skipf("no other test renders this example: %s does not exist", varFile)
			}

			if rename, ok := renames[name]; ok {
				renamedFolder := filepath.Join(t.TempDir(), name)
				require.NoError(t, os.CopyFS(renamedFolder, os.DirFS(templateFolder)))
				require.NoError(t, os.Rename(filepath.Join(renamedFolder, rename.from), filepath.Join(renamedFolder, rename.to)))

				templateFolder = renamedFolder
			}

			args := []string{"--template-url", templateFolder, "--var-file", varFile, "--var", "RemoteBranch=v0.12.1"}
			if name == "shell-disabled" {
				args = append(args, "--no-hooks", "--no-shell")
			}

			withoutRoot := filepath.Join(t.TempDir(), "output")
			require.NoError(t, runCLI(append(args, "--output-folder", withoutRoot)...))

			withRoot := filepath.Join(t.TempDir(), "output")
			require.NoError(t, runCLI(append(args, "--output-folder", withRoot, "--output-root", withRoot)...))

			assert.Equal(t, readTree(t, withoutRoot), readTree(t, withRoot))
		})
	}
}

// runCLI runs boilerplate with --non-interactive, which also runs every hook and shell command without asking.
func runCLI(args ...string) error {
	return cli.CreateBoilerplateCli().Run(append([]string{"boilerplate", "--non-interactive"}, args...))
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		filePath := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(filePath), 0o755))
		require.NoError(t, os.WriteFile(filePath, []byte(content), 0o644))
	}
}

type treeEntry struct {
	content string
	mode    fs.FileMode
}

// readTree returns the files and folders in dir by their path below it. The path of dir itself is a dot.
func readTree(t *testing.T, dir string) map[string]treeEntry {
	t.Helper()

	tree := map[string]treeEntry{}
	dirFS := os.DirFS(dir)

	err := fs.WalkDir(dirFS, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		var content []byte

		if !entry.IsDir() {
			content, err = fs.ReadFile(dirFS, name)
			if err != nil {
				return err
			}
		}

		tree[name] = treeEntry{content: string(content), mode: info.Mode()}

		return nil
	})
	require.NoError(t, err)

	return tree
}
