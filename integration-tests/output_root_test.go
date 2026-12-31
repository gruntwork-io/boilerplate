package integrationtests_test

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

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

// Templates get the options as .This.Options. A method of the output root would let them write files anywhere, and
// --no-hooks and --no-shell wouldn't stop that.
func TestTemplateCannotCallOutputRoot(t *testing.T) {
	t.Parallel()

	// The arguments fit the functions of package options. If one of those became a method again, its call would succeed.
	testCases := []struct {
		name string
		call string
	}{
		{name: "WriteFile", call: `WriteFile .Target ((now).AppendFormat nil "written") 0o644 "file.txt"`},
		{name: "MkdirAll", call: `MkdirAll .Target 0o755 "file.txt"`},
		{name: "Check", call: `Check .Target "file.txt"`},
		{name: "Close", call: `Close`},
	}

	for _, tc := range testCases {
		for _, withRoot := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s with output root %t", tc.name, withRoot), func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				templateDir := filepath.Join(dir, "template")
				rootDir := filepath.Join(dir, "root")

				writeFiles(t, templateDir, map[string]string{
					"boilerplate.yml": "",
					"file.txt":        "{{ .This.Options.OutputRoot." + tc.call + " }}",
				})

				args := []string{
					"--template-url", templateDir,
					"--output-folder", filepath.Join(rootDir, "output"),
					"--var", "Target=" + filepath.Join(rootDir, "target"),
					"--no-hooks",
					"--no-shell",
				}
				if withRoot {
					args = append(args, "--output-root", rootDir)
				}

				err := runCLI(args...)

				tree := readTree(t, dir)
				assert.NotContains(t, tree, "root/target")
				assert.NotContains(t, tree, "root/output/file.txt")

				var execErr template.ExecError
				require.ErrorAs(t, err, &execErr)
			})
		}
	}
}

func TestTemplateOptionsLeaveOutOutputRoot(t *testing.T) {
	t.Parallel()

	// The YAML encoder writes field names in lower case.
	testCases := []struct {
		helper       string
		outputFolder string
		outputRoot   string
	}{
		{helper: "toJson", outputFolder: "OutputFolder", outputRoot: "OutputRoot"},
		{helper: "toYaml", outputFolder: "outputfolder", outputRoot: "outputroot"},
	}

	for _, tc := range testCases {
		for _, withRoot := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s with output root %t", tc.helper, withRoot), func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				templateDir := filepath.Join(dir, "template")
				outputDir := filepath.Join(dir, "output")

				writeFiles(t, templateDir, map[string]string{
					"boilerplate.yml": "",
					"options.txt":     "{{ " + tc.helper + " .This.Options }}",
				})

				args := []string{"--template-url", templateDir, "--output-folder", outputDir}
				if withRoot {
					args = append(args, "--output-root", outputDir)
				}

				require.NoError(t, runCLI(args...))

				content, err := os.ReadFile(filepath.Join(outputDir, "options.txt"))
				require.NoError(t, err)

				// JSON is YAML too.
				var fields map[string]any
				require.NoError(t, yaml.Unmarshal(content, &fields))
				assert.Contains(t, fields, tc.outputFolder)
				assert.NotContains(t, fields, tc.outputRoot)
			})
		}
	}
}

func TestOutputRootAfterStrayArgumentIsError(t *testing.T) {
	t.Parallel()

	// A flag that ends in = has its value in the same argument.
	testCases := []struct {
		name  string
		stray string
		flag  string
		named string
	}{
		{name: "two dashes", stray: "true", flag: "--output-root", named: "true"},
		{name: "one dash", stray: "true", flag: "-output-root", named: "true"},
		{name: "two dashes and =", stray: "true", flag: "--output-root=", named: "true"},
		{name: "one dash and =", stray: "true", flag: "-output-root=", named: "true"},
		{name: "empty stray argument", stray: "", flag: "--output-root", named: ""},
		{
			name:  "stray template URL with a password",
			stray: "git::https://user:s3cr3t@127.0.0.1:1/x.git",
			flag:  "--output-root",
			named: "git::https://user:redacted@127.0.0.1:1/x.git",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			templateDir := filepath.Join(dir, "template")
			rootDir := filepath.Join(dir, "root")

			writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "file.txt": "outside"})

			before := readTree(t, dir)

			args := []string{"--template-url", templateDir, "--output-folder", filepath.Join(dir, "outside"), tc.stray}
			if strings.HasSuffix(tc.flag, "=") {
				args = append(args, tc.flag+rootDir)
			} else {
				args = append(args, tc.flag, rootDir)
			}

			err := runCLI(args...)

			assert.Equal(t, before, readTree(t, dir))
			require.ErrorIs(t, err, options.ErrOutputRootOptionNotRead)
			require.ErrorContains(t, err, strconv.Quote(tc.named))
			assert.NotContains(t, err.Error(), "s3cr3t")
		})
	}
}

func TestOtherFlagAfterStrayArgumentIsStillIgnored(t *testing.T) {
	t.Parallel()

	markerConfig := markerConfigUnix
	if runtime.GOOS == "windows" {
		markerConfig = markerConfigWindows
	}

	dir := t.TempDir()
	templateDir := filepath.Join(dir, "template")
	outputDir := filepath.Join(dir, "output")

	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": markerConfig, "file.txt": "inside"})

	require.NoError(t, runCLI("--template-url", templateDir, "--output-folder", outputDir, "true", "--no-hooks"))
	assert.FileExists(t, filepath.Join(outputDir, "file.txt"))
	assert.FileExists(t, filepath.Join(templateDir, "hook-ran"))
}

// Each run has its own copy of these folders, and enters its working directory through the link:
//
//	link -> real/deep   the working directory
//	gen                 what ../gen is in the text of the working directory's path
//	real/gen            what ../gen is for the operating system, except on Windows
//
// t.Chdir also sets PWD, as a shell does. It doesn't allow parallel tests.
func TestOutputRootWritesWhereRunWithoutItDoes(t *testing.T) {
	// A root that starts with a slash is below the folder that holds all of these.
	testCases := []struct {
		name  string
		root  string
		wrote string
		args  []string
	}{
		{
			name:  "root and output folder",
			root:  "../gen",
			wrote: "real/gen/file.txt",
			args:  []string{"--template-url", "template", "--output-folder", "../gen"},
		},
		{
			name:  "dependency",
			root:  "/",
			wrote: "real/gen/file.txt",
			args:  []string{"--template-url", "parent", "--output-folder", "."},
		},
		{
			name:  "manifest in the output folder",
			root:  "../gen",
			wrote: "real/gen/" + manifest.DefaultManifestFilename,
			args:  []string{"--template-url", "template", "--output-folder", "../gen", "--manifest"},
		},
		{
			name:  "manifest file",
			root:  "/",
			wrote: "real/gen/manifest.json",
			args:  []string{"--template-url", "template", "--output-folder", ".", "--manifest-file", "../gen/manifest.json"},
		},
		{
			name:  "output folder below a root that is spelled through the link",
			root:  "/link",
			wrote: "real/deep/out/file.txt",
			args:  []string{"--template-url", "template", "--output-folder", "out"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			withoutRoot := newLinkedLayout(t)
			t.Chdir(filepath.Join(withoutRoot, "link"))
			require.NoError(t, runCLI(tc.args...))

			withRoot := newLinkedLayout(t)
			before := readTree(t, filepath.Join(withRoot, "gen"))

			root := tc.root
			if strings.HasPrefix(root, "/") {
				root = filepath.Join(withRoot, root)
			}

			t.Chdir(filepath.Join(withRoot, "link"))

			err := runCLI(append(tc.args, "--output-root", root)...)

			for _, folder := range []string{"gen", "real"} {
				want := readTreeWithoutTimestamps(t, filepath.Join(withoutRoot, folder))
				assert.Equal(t, want, readTreeWithoutTimestamps(t, filepath.Join(withRoot, folder)))
			}

			// Windows does resolve .. in the text of the path, so there both runs write to gen.
			if runtime.GOOS != "windows" {
				assert.FileExists(t, filepath.Join(withRoot, tc.wrote))
				assert.Equal(t, before, readTree(t, filepath.Join(withRoot, "gen")))
			}

			require.NoError(t, err)
		})
	}
}

func TestOutputRootRefusalHidesPassword(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name         string
		outputFolder string
		manifestFile string
		refused      string
	}{
		{name: "output folder", outputFolder: "outside", manifestFile: "root/manifest.json", refused: "outside"},
		{name: "manifest file", outputFolder: "root/output", manifestFile: "outside.json", refused: "outside.json"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			// The refusal comes before the template is fetched. Nothing listens on this port.
			err := runCLI(
				"--template-url", "git::https://user:s3cr3t@127.0.0.1:1/x.git",
				"--output-root", filepath.Join(dir, "root"),
				"--output-folder", filepath.Join(dir, tc.outputFolder),
				"--manifest-file", filepath.Join(dir, tc.manifestFile),
			)

			var outsideErr options.OutsideOutputRootErr
			require.ErrorAs(t, err, &outsideErr)
			assert.Equal(t, filepath.Join(dir, tc.refused), outsideErr.Path)
			assert.Equal(t, "git::https://user:redacted@127.0.0.1:1/x.git", outsideErr.Template)
			assert.NotContains(t, err.Error(), "s3cr3t")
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

// newLinkedLayout creates the folders that TestOutputRootWritesWhereRunWithoutItDoes describes, and returns the one that
// holds them. It skips the test if Windows doesn't let this user create symlinks.
func newLinkedLayout(t *testing.T) string {
	t.Helper()

	// On macOS the temp folder is itself below a link. An absolute root has to be spelled as the operating system
	// spells ../gen.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	writeFiles(t, dir, map[string]string{
		"gen/file.txt":                       "original",
		"real/gen/other.txt":                 "original",
		"real/deep/template/boilerplate.yml": "",
		"real/deep/template/file.txt":        "new",
		"real/deep/parent/boilerplate.yml":   "dependencies:\n  - name: dep\n    template-url: ../template\n    output-folder: ../gen\n",
	})

	err = os.Symlink(filepath.Join("real", "deep"), filepath.Join(dir, "link"))
	if err != nil && runtime.GOOS == "windows" {
		t.Skipf("skipping because Windows didn't create a symlink: %v", err)
	}

	require.NoError(t, err)

	return dir
}

// readTreeWithoutTimestamps is readTree without the lines in which a manifest gives the time of its run.
func readTreeWithoutTimestamps(t *testing.T, dir string) map[string]treeEntry {
	t.Helper()

	timestamp := regexp.MustCompile(`(?m)^.*\bTimestamp\b.*$`)
	tree := readTree(t, dir)

	for name, entry := range tree {
		entry.content = timestamp.ReplaceAllString(entry.content, "")
		tree[name] = entry
	}

	return tree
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
