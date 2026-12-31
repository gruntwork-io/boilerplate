package templates_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/options"
	"github.com/gruntwork-io/boilerplate/pkg/logging"
	"github.com/gruntwork-io/boilerplate/templates"
	"github.com/gruntwork-io/boilerplate/testutil"
	"github.com/gruntwork-io/boilerplate/variables"
)

// templateURL is what runTemplateInRoot gives as the URL of the template it runs. It's only used in errors, because the
// template is read from the template folder.
const templateURL = "../template"

const dependencyConfig = `
dependencies:
  - name: dep
    template-url: ../dep
    output-folder: "{{ .Folder }}"
`

func TestProcessTemplateRejectsDependencyOutsideOutputRoot(t *testing.T) {
	t.Parallel()

	const nestedConfig = `
dependencies:
  - name: middle
    template-url: ../middle
    output-folder: ./middle
`

	const forEachConfig = `
dependencies:
  - name: dep
    template-url: ../dep
    output-folder: '{{ if eq .__each__ "outside" }}{{ .Folder }}{{ else }}./inside{{ end }}'
    for_each: [inside, outside]
`

	// Every folder leads to a/outside. An empty one stands for its absolute path.
	testCases := []struct {
		name         string
		config       string
		folder       string
		wantTemplate string
	}{
		{name: "direct with dots", config: dependencyConfig, folder: "../../outside", wantTemplate: templateURL},
		{name: "direct with absolute path", config: dependencyConfig, wantTemplate: templateURL},
		{name: "nested with dots", config: nestedConfig, folder: "../../../outside", wantTemplate: "../middle"},
		{name: "nested with absolute path", config: nestedConfig, wantTemplate: "../middle"},
		{name: "for_each with dots", config: forEachConfig, folder: "../../outside", wantTemplate: templateURL},
		{name: "for_each with absolute path", config: forEachConfig, wantTemplate: templateURL},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, templateDir, outputDir := newTemplateLayout(t)
			writeFiles(t, root, map[string]string{
				"template/boilerplate.yml": tc.config,
				"middle/boilerplate.yml":   dependencyConfig,
				"dep/boilerplate.yml":      "",
				"dep/file.txt":             "new",
			})

			outputRootDir := filepath.Join(root, "a", "b")
			outside := filepath.Join(root, "a", "outside")
			folder := tc.folder

			if folder == "" {
				// An output folder is absolute if it starts with a slash. On Windows that leaves out the drive, which is
				// then the working directory's.
				folder = strings.TrimPrefix(filepath.ToSlash(outside), filepath.VolumeName(outside))

				var err error

				outside, err = filepath.Abs(folder)
				require.NoError(t, err)
			}

			before := listEntries(t, root)

			err := runTemplateInRoot(t, templateDir, outputDir, outputRootDir, map[string]any{"Folder": folder})

			requireRefusal(t, err, options.OutsideOutputRootErr{Path: outside, Root: outputRootDir, Template: tc.wantTemplate})
			assert.NoDirExists(t, outside)
			assert.Empty(t, entriesOutside(t, root, outputRootDir, before))
		})
	}
}

func TestProcessTemplateKeepsDependencyInsideOutputRoot(t *testing.T) {
	t.Parallel()

	root, templateDir, outputDir := newTemplateLayout(t)
	writeFiles(t, root, map[string]string{
		"template/boilerplate.yml": dependencyConfig,
		"dep/boilerplate.yml":      "",
		"dep/file.txt":             "new",
	})

	outputRootDir := filepath.Join(root, "a", "b")

	err := runTemplateInRoot(t, templateDir, outputDir, outputRootDir, map[string]any{"Folder": "../sibling"})
	require.NoError(t, err)
	requireFileContent(t, filepath.Join(outputRootDir, "sibling", "file.txt"), "new")
}

func TestProcessTemplateRejectsSymlinkOutsideOutputRoot(t *testing.T) {
	t.Parallel()

	const jsonnetConfig = `
engines:
  - path: "*.jsonnet"
    template_engine: jsonnet
`

	testCases := []struct {
		files        map[string]string
		name         string
		link         string
		target       string
		wantTemplate string
	}{
		{
			name:         "linked folder",
			files:        map[string]string{"sub/file.txt": "new"},
			link:         "sub",
			target:       "../../../outside",
			wantTemplate: "sub",
		},
		{
			name:         "linked file",
			files:        map[string]string{"file.txt": "new"},
			link:         "file.txt",
			target:       "../../../outside/file.txt",
			wantTemplate: "file.txt",
		},
		{
			name:         "linked file that is copied because it is binary",
			files:        map[string]string{"file.bin": "\x00\x01"},
			link:         "file.bin",
			target:       "../../../outside/file.txt",
			wantTemplate: "file.bin",
		},
		{
			name:         "dangling link",
			files:        map[string]string{"file.txt": "new"},
			link:         "file.txt",
			target:       "../../../outside/missing.txt",
			wantTemplate: "file.txt",
		},
		{
			name:         "name that a jsonnet template is written to",
			files:        map[string]string{"boilerplate.yml": jsonnetConfig, "x.json.jsonnet": "function(boilerplateVars) {}"},
			link:         "x.json",
			target:       "../../../outside/file.txt",
			wantTemplate: "x.json.jsonnet",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, templateDir, outputDir := newTemplateLayout(t)
			writeFiles(t, root, map[string]string{"template/boilerplate.yml": "", "outside/file.txt": "original"})
			writeFiles(t, templateDir, tc.files)

			link := filepath.Join(outputDir, tc.link)
			symlink(t, filepath.FromSlash(tc.target), link)

			before := listEntries(t, root)

			err := runTemplateInRoot(t, templateDir, outputDir, outputDir, nil)

			wantTemplate := filepath.ToSlash(filepath.Join(templateDir, tc.wantTemplate))
			requireRefusal(t, err, options.OutsideOutputRootErr{Path: link, Root: outputDir, Template: wantTemplate})
			requireFileContent(t, filepath.Join(root, "outside", "file.txt"), "original")
			assert.Empty(t, entriesOutside(t, root, outputDir, before))
		})
	}
}

func TestProcessTemplateFollowsRelativeSymlinkInsideOutputRoot(t *testing.T) {
	t.Parallel()

	_, templateDir, outputDir := newTemplateLayout(t)
	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "sub/file.txt": "new"})

	realDir := filepath.Join(outputDir, "real")
	require.NoError(t, os.Mkdir(realDir, 0o755))
	symlink(t, "real", filepath.Join(outputDir, "sub"))

	err := runTemplateInRoot(t, templateDir, outputDir, outputDir, nil)
	require.NoError(t, err)
	requireFileContent(t, filepath.Join(realDir, "file.txt"), "new")
}

func TestProcessTemplateRejectsAbsoluteSymlinkInsideOutputRoot(t *testing.T) {
	t.Parallel()

	_, templateDir, outputDir := newTemplateLayout(t)
	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "sub/file.txt": "new"})

	realDir := filepath.Join(outputDir, "real")
	link := filepath.Join(outputDir, "sub")

	require.NoError(t, os.Mkdir(realDir, 0o755))
	symlink(t, realDir, link)

	err := runTemplateInRoot(t, templateDir, outputDir, outputDir, nil)

	wantTemplate := filepath.ToSlash(filepath.Join(templateDir, "sub"))
	requireRefusal(t, err, options.OutsideOutputRootErr{Path: link, Root: outputDir, Template: wantTemplate})
	assert.NoFileExists(t, filepath.Join(realDir, "file.txt"))
}

func TestProcessTemplateKeepsFilesWrittenBeforeRefusal(t *testing.T) {
	t.Parallel()

	_, templateDir, outputDir := newTemplateLayout(t)
	writeFiles(t, templateDir, map[string]string{"boilerplate.yml": "", "a.txt": "new", "b.txt": "new"})

	link := filepath.Join(outputDir, "b.txt")
	symlink(t, filepath.FromSlash("../../../outside.txt"), link)

	err := runTemplateInRoot(t, templateDir, outputDir, outputDir, nil)

	wantTemplate := filepath.ToSlash(filepath.Join(templateDir, "b.txt"))
	requireRefusal(t, err, options.OutsideOutputRootErr{Path: link, Root: outputDir, Template: wantTemplate})
	requireFileContent(t, filepath.Join(outputDir, "a.txt"), "new")
}

func TestProcessTemplateHidesPasswordWhenDependencyIsRefused(t *testing.T) {
	t.Parallel()

	root, templateDir, outputDir := newTemplateLayout(t)
	writeFiles(t, root, map[string]string{
		"template/boilerplate.yml": dependencyConfig,
		"dep/boilerplate.yml":      "",
	})

	err := runTemplateURLInRoot(
		t,
		"git::https://user:s3cr3t@example.com/x.git",
		templateDir,
		outputDir,
		outputDir,
		map[string]any{"Folder": "../outside"},
	)

	requireRefusal(t, err, options.OutsideOutputRootErr{
		Path:     filepath.Join(filepath.Dir(outputDir), "outside"),
		Root:     outputDir,
		Template: "git::https://user:redacted@example.com/x.git",
	})
	assert.NotContains(t, err.Error(), "s3cr3t")
}

// runTemplateInRoot is runTemplate with outputRootDir as the output root.
func runTemplateInRoot(t *testing.T, templateDir, outputDir, outputRootDir string, vars map[string]any) error {
	t.Helper()

	return runTemplateURLInRoot(t, templateURL, templateDir, outputDir, outputRootDir, vars)
}

// runTemplateURLInRoot is runTemplateInRoot with url as the URL of the template.
func runTemplateURLInRoot(t *testing.T, url, templateDir, outputDir, outputRootDir string, vars map[string]any) error {
	t.Helper()

	outputRoot, err := options.OpenOutputRoot(outputRootDir, url)
	require.NoError(t, err)

	defer func() {
		require.NoError(t, options.CloseOutputRoot(outputRoot))
	}()

	opts := testutil.CreateTestOptionsWithOutput(templateDir, outputDir)
	opts.TemplateURL = url
	opts.OutputRoot = outputRoot
	opts.Vars = vars

	_, err = templates.ProcessTemplateWithContext(t.Context(), logging.Discard(), opts, opts, &variables.Dependency{})

	return err
}

// requireRefusal checks that err is an OutsideOutputRootErr with the path, root and template of want.
func requireRefusal(t *testing.T, err error, want options.OutsideOutputRootErr) {
	t.Helper()

	var rootErr options.OutsideOutputRootErr
	require.ErrorAs(t, err, &rootErr)
	assert.Equal(t, want.Path, rootErr.Path)
	assert.Equal(t, want.Root, rootErr.Root)
	assert.Equal(t, want.Template, rootErr.Template)
}

func requireFileContent(t *testing.T, path, want string) {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, want, string(content))
}

// symlink creates link, which leads to target. It skips the test if Windows doesn't let this user create symlinks.
func symlink(t *testing.T, target, link string) {
	t.Helper()

	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS == "windows" {
		t.Skipf("skipping because Windows didn't create a symlink: %v", err)
	}

	require.NoError(t, err)
}
