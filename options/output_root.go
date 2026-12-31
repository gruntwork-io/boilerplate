package options

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// OutputRoot confines writes to one folder, symlinks included. A nil *OutputRoot confines nothing: the functions that
// take one then do what package os does.
//
// Those functions take the path as package os would: absolute, or relative to the working directory. The template they
// take is the one the write comes from, and is only used in the error. They are safe for concurrent use.
//
// They aren't methods, and OutputRoot has no exported method or field, because templates get the options as
// .This.Options. A template can call any exported method it finds there, and so could write files itself.
type OutputRoot struct {
	root *os.Root
	// errEscape is the error os.Root gives for a path that leaves the root. Package os doesn't export it.
	errEscape error
	dir       string
}

// OpenOutputRoot opens dir as an output root, and creates it if it doesn't exist. It returns an OutsideOutputRootErr if
// one of outputs, the paths that the template is known to write to, is outside dir. The caller closes the root.
func OpenOutputRoot(dir, template string, outputs ...string) (*OutputRoot, error) {
	if dir == "" {
		return nil, ErrOutputRootOptionCannotBeEmpty
	}

	absDir, err := absPath(dir)
	if err != nil {
		return nil, err
	}

	outputRoot := &OutputRoot{dir: absDir}

	// This comes before dir is created, so that a run that can't succeed creates nothing. Symlinks can only be checked
	// once dir is open.
	for _, output := range outputs {
		if _, err := outputRoot.nameInRoot(output, template); err != nil {
			return nil, err
		}
	}

	// This is the mode that package templates creates the output folder with. The root can be that folder, which has to
	// get the same mode as it does without a root.
	const defaultDirPerm = 0o777

	if err := os.MkdirAll(absDir, defaultDirPerm); err != nil {
		return nil, fmt.Errorf("creating the --%s folder: %w", OptOutputRoot, err)
	}

	root, err := os.OpenRoot(absDir)
	if err != nil {
		return nil, fmt.Errorf("opening the --%s folder: %w", OptOutputRoot, err)
	}

	outputRoot.root = root

	_, escapeErr := root.Stat("..")

	outputRoot.errEscape = errors.Unwrap(escapeErr)
	if outputRoot.errEscape == nil {
		err := fmt.Errorf("can't confine writes to the --%s folder %s: os.Root gives no error for its parent folder", OptOutputRoot, absDir)
		return nil, errors.Join(err, root.Close())
	}

	for _, output := range outputs {
		if err := CheckOutput(outputRoot, output, template); err != nil {
			return nil, errors.Join(err, root.Close())
		}
	}

	return outputRoot, nil
}

// CloseOutputRoot closes r. Writes through it fail from then on.
func CloseOutputRoot(r *OutputRoot) error {
	if r == nil {
		return nil
	}

	return r.root.Close()
}

// CheckOutput returns an OutsideOutputRootErr if a write to path would be refused, and nil if not. A path that can't be
// written for another reason passes, and the write reports it.
func CheckOutput(r *OutputRoot, path, template string) error {
	if r == nil {
		return nil
	}

	name, err := r.nameInRoot(path, template)
	if err != nil {
		return err
	}

	if _, err := r.root.Stat(name); errors.Is(err, r.errEscape) {
		return r.nameRefusal(err, name, template)
	}

	return nil
}

// MkdirAll is os.MkdirAll, except that it returns an OutsideOutputRootErr for a path outside r.
func MkdirAll(r *OutputRoot, path string, perm os.FileMode, template string) error {
	if r == nil {
		return os.MkdirAll(path, perm)
	}

	name, err := r.nameInRoot(path, template)
	if err != nil {
		return err
	}

	return r.nameRefusal(r.root.MkdirAll(name, perm), name, template)
}

// WriteFile is os.WriteFile, except that it returns an OutsideOutputRootErr for a path outside r.
func WriteFile(r *OutputRoot, path string, data []byte, perm os.FileMode, template string) error {
	if r == nil {
		return os.WriteFile(path, data, perm)
	}

	name, err := r.nameInRoot(path, template)
	if err != nil {
		return err
	}

	// os.Root returns an error for a mode with setuid, setgid or sticky set, so only the permission bits are passed on.
	return r.nameRefusal(r.root.WriteFile(name, data, perm.Perm()), name, template)
}

// nameInRoot returns path relative to the root, as os.Root takes it. It looks at the path alone, not at symlinks.
func (r *OutputRoot) nameInRoot(path, template string) (string, error) {
	absOutput, err := absPath(path)
	if err != nil {
		return "", err
	}

	// Rel fails if the two are on different Windows volumes. filepath.IsLocal would also reject the names that Windows
	// reserves, which aren't outside the root: os.Root refuses those itself.
	name, err := filepath.Rel(r.dir, absOutput)
	if err != nil || startsWithParent(name) {
		return "", r.newRefusal(nil, absOutput, template)
	}

	return name, nil
}

// nameRefusal turns os.Root's escape error into an OutsideOutputRootErr, and returns any other err, or nil, as it is.
func (r *OutputRoot) nameRefusal(err error, name, template string) error {
	if !errors.Is(err, r.errEscape) {
		return err
	}

	return r.newRefusal(err, filepath.Join(r.dir, name), template)
}

// newRefusal is the only place that makes an OutsideOutputRootErr, so that none of them shows a password.
func (r *OutputRoot) newRefusal(err error, path, template string) OutsideOutputRootErr {
	return OutsideOutputRootErr{Err: err, Path: path, Root: r.dir, Template: RedactURL(template)}
}

// absPath is filepath.Abs, except for a relative path that climbs out of the working directory. Abs resolves its ".."
// in the text of $PWD. The operating system goes up from the real folder, which is a different one if the working
// directory was entered through a symlink. With Abs, a run with an output root would then write to another folder than
// one without.
func absPath(path string) (string, error) {
	// Windows resolves ".." in the text itself. EvalSymlinks would also turn short names such as RUNNER~1 into long ones.
	if runtime.GOOS == "windows" {
		return filepath.Abs(path)
	}

	path = filepath.Clean(path)
	if !startsWithParent(path) {
		return filepath.Abs(path)
	}

	workingDir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	realWorkingDir, err := filepath.EvalSymlinks(workingDir)
	if err != nil {
		return "", err
	}

	return filepath.Join(realWorkingDir, path), nil
}

// startsWithParent reports whether path, which is relative and clean, leads out of the folder it is relative to.
func startsWithParent(path string) bool {
	return path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator))
}

var (
	// urlPassword matches from the :// up to the last @ of the host part. The group is all but the password and the @.
	urlPassword = regexp.MustCompile(`(://[^/?#:]*:)[^/?#]*@`)
	// urlSecretParam has the names in redactedParams, which go-getter doesn't export, from its url.go at v1.8.10.
	urlSecretParam = regexp.MustCompile(`([?&](?:sshkey|aws_access_key_id|aws_access_key_secret|aws_access_token)=)[^&#]*`)
)

// RedactURL replaces the secrets that go-getter's RedactURL does, a password and some query parameters, and leaves the
// rest of text as it is. It doesn't parse text, which can be a file path, a URL with a prefix such as git::, one of the
// form git@host:path, or no valid URL.
func RedactURL(text string) string {
	text = urlPassword.ReplaceAllString(text, "${1}redacted@")

	return urlSecretParam.ReplaceAllString(text, "${1}redacted")
}

// OutsideOutputRootErr is returned when a template would write outside the output root. Path and Root are absolute.
// Template is a file path, or a template URL as RedactURL returns it.
type OutsideOutputRootErr struct {
	// Err is nil if Path itself is outside Root. If Path is below Root, it's the error with which os.Root refused it,
	// for a symlink or for a name that Windows reserves.
	Err      error
	Path     string
	Root     string
	Template string
}

func (err OutsideOutputRootErr) Error() string {
	if err.Err == nil {
		return fmt.Sprintf("refusing to write %s for template %s: it is outside the output root %s", err.Path, err.Template, err.Root)
	}

	return fmt.Sprintf(
		"refusing to write %s for template %s: below the output root %s it goes through a symlink that is absolute or leads outside, or has a name that Windows doesn't allow",
		err.Path,
		err.Template,
		err.Root,
	)
}

func (err OutsideOutputRootErr) Unwrap() error {
	return err.Err
}
