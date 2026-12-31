package options_test

import (
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	getter "github.com/hashicorp/go-getter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/options"
)

const templateURL = "../template"

func TestOpenOutputRootCreatesMissingFolder(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "a", "b")

	outputRoot, err := options.OpenOutputRoot(dir, templateURL, filepath.Join(dir, "output"))
	require.NoError(t, err)
	require.NoError(t, options.CloseOutputRoot(outputRoot))
	assert.DirExists(t, dir)
}

func TestOpenOutputRootRefusesOutputOutside(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	dir := filepath.Join(parent, "root")
	outside := filepath.Join(parent, "root-outside")

	_, err := options.OpenOutputRoot(dir, templateURL, filepath.Join(dir, "output"), outside)
	requireRefusal(t, err, options.OutsideOutputRootErr{Path: outside, Root: dir, Template: templateURL})

	entries, err := os.ReadDir(parent)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestOpenOutputRootRefusesOutputThroughSymlink(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "root")
	link := filepath.Join(dir, "link")

	require.NoError(t, os.Mkdir(dir, 0o755))
	symlink(t, filepath.Join("..", "outside"), link)

	_, err := options.OpenOutputRoot(dir, templateURL, link)
	requireRefusal(t, err, options.OutsideOutputRootErr{Path: link, Root: dir, Template: templateURL})
}

func TestOpenOutputRootRejectsEmptyFolder(t *testing.T) {
	t.Parallel()

	_, err := options.OpenOutputRoot("", templateURL)
	require.ErrorIs(t, err, options.ErrOutputRootOptionCannotBeEmpty)
}

func TestOpenOutputRootRejectsFile(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("original"), 0o644))

	_, err := options.OpenOutputRoot(file, templateURL)

	var pathErr *fs.PathError
	require.ErrorAs(t, err, &pathErr)
	assert.Equal(t, file, pathErr.Path)
}

func TestOutputRootRefusesPathOutside(t *testing.T) {
	t.Parallel()

	outputRoot, dir := openOutputRoot(t)
	outside := dir + "-outside"
	want := options.OutsideOutputRootErr{Path: outside, Root: dir, Template: templateURL}

	requireRefusal(t, options.MkdirAll(outputRoot, outside, 0o755, templateURL), want)
	assert.NoDirExists(t, outside)

	requireRefusal(t, options.WriteFile(outputRoot, outside, []byte("new"), 0o644, templateURL), want)
	assert.NoFileExists(t, outside)
}

func TestOutputRootRefusesWindowsPath(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("skipping because these paths are only special on Windows")
	}

	outputRoot, dir := openOutputRoot(t)

	testCases := []struct {
		name string
		path string
	}{
		{name: "another drive", path: `Z:\outside`},
		{name: "UNC path", path: `\\server\share\outside`},
		{name: "path that starts with a backslash", path: `\outside`},
		{name: "reserved name", path: filepath.Join(dir, "NUL")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Abs puts the working directory's drive before a backslash. Some versions of Windows also make it turn a
			// reserved name into a device path.
			absPath, err := filepath.Abs(tc.path)
			require.NoError(t, err)

			err = options.CheckOutput(outputRoot, tc.path, templateURL)
			requireRefusal(t, err, options.OutsideOutputRootErr{Path: absPath, Root: dir, Template: templateURL})
		})
	}
}

func TestOutputRootWritesNameThatStartsWithTwoDots(t *testing.T) {
	t.Parallel()

	outputRoot, dir := openOutputRoot(t)
	file := filepath.Join(dir, "..file")

	require.NoError(t, options.CheckOutput(outputRoot, file, templateURL))
	require.NoError(t, options.WriteFile(outputRoot, file, []byte("new"), 0o644, templateURL))
	requireFileContent(t, file, "new")
}

func TestOutputRootWritesFileWithSetuidMode(t *testing.T) {
	t.Parallel()

	outputRoot, dir := openOutputRoot(t)
	file := filepath.Join(dir, "file.sh")

	require.NoError(t, options.WriteFile(outputRoot, file, []byte("new"), 0o755|os.ModeSetuid, templateURL))
	requireFileContent(t, file, "new")
}

func TestNilOutputRootWritesAnywhere(t *testing.T) {
	t.Parallel()

	var outputRoot *options.OutputRoot

	folder := filepath.Join(t.TempDir(), "a", "b")
	file := filepath.Join(folder, "file.txt")

	require.NoError(t, options.CheckOutput(outputRoot, file, templateURL))
	require.NoError(t, options.MkdirAll(outputRoot, folder, 0o755, templateURL))
	require.NoError(t, options.WriteFile(outputRoot, file, []byte("new"), 0o644, templateURL))
	require.NoError(t, options.CloseOutputRoot(outputRoot))
	requireFileContent(t, file, "new")
}

func TestRedactURLMatchesGoGetter(t *testing.T) {
	t.Parallel()

	// These are the parameters that go-getter reads from a URL, sorted, because its RedactURL sorts them.
	params := []string{
		"archive",
		"aws_access_key_id",
		"aws_access_key_secret",
		"aws_access_token",
		"aws_profile",
		"checksum",
		"depth",
		"filename",
		"ref",
		"region",
		"rev",
		"sshkey",
		"version",
	}

	testCases := []struct {
		name string
		url  string
	}{
		{name: "password", url: "https://user:s3cr3t@example.com/x.git?ref=v1"},
		{name: "user without password", url: "ssh://git@example.com/x.git"},
		{name: "query parameters", url: "https://example.com/x.git?" + strings.Join(params, "=value&") + "=value"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parsed, err := url.Parse(tc.url)
			require.NoError(t, err)
			assert.Equal(t, "git::"+getter.RedactURL(parsed), options.RedactURL("git::"+tc.url))
		})
	}
}

func TestRedactURLKeepsPlainPath(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"../template", "/templates/a:b@c", `C:\templates\a@b`} {
		assert.Equal(t, path, options.RedactURL(path))
	}
}

// openOutputRoot opens a new folder as the output root, and closes it when the test and its subtests end. Its parent
// folder is empty but for the root.
func openOutputRoot(t *testing.T) (*options.OutputRoot, string) {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "root")

	outputRoot, err := options.OpenOutputRoot(dir, templateURL)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, options.CloseOutputRoot(outputRoot))
	})

	return outputRoot, dir
}

// requireRefusal checks that err is an OutsideOutputRootErr with the path, root and template of want, and that its
// message names them.
func requireRefusal(t *testing.T, err error, want options.OutsideOutputRootErr) {
	t.Helper()

	var rootErr options.OutsideOutputRootErr
	require.ErrorAs(t, err, &rootErr)
	assert.Equal(t, want.Path, rootErr.Path)
	assert.Equal(t, want.Root, rootErr.Root)
	assert.Equal(t, want.Template, rootErr.Template)

	require.ErrorContains(t, err, want.Path)
	require.ErrorContains(t, err, want.Root)
	require.ErrorContains(t, err, want.Template)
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
