package options

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OutputRoot confines writes to one folder, symlinks included. A nil *OutputRoot confines nothing: its methods do what
// package os does.
//
// Its methods take the path as package os would: absolute, or relative to the working directory. The template they take
// is the one the write comes from, and is only used in the error. They are safe for concurrent use.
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

	absDir, err := filepath.Abs(dir)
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
		if err := outputRoot.Check(output, template); err != nil {
			return nil, errors.Join(err, root.Close())
		}
	}

	return outputRoot, nil
}

// Close closes the root. Writes through it fail from then on.
func (r *OutputRoot) Close() error {
	if r == nil {
		return nil
	}

	return r.root.Close()
}

// Check returns an OutsideOutputRootErr if a write to path would be refused, and nil if not. A path that can't be
// written for another reason passes, and the write reports it.
func (r *OutputRoot) Check(path, template string) error {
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

// MkdirAll is os.MkdirAll, except that it returns an OutsideOutputRootErr for a path outside the root.
func (r *OutputRoot) MkdirAll(path string, perm os.FileMode, template string) error {
	if r == nil {
		return os.MkdirAll(path, perm)
	}

	name, err := r.nameInRoot(path, template)
	if err != nil {
		return err
	}

	return r.nameRefusal(r.root.MkdirAll(name, perm), name, template)
}

// WriteFile is os.WriteFile, except that it returns an OutsideOutputRootErr for a path outside the root.
func (r *OutputRoot) WriteFile(path string, data []byte, perm os.FileMode, template string) error {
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
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}

	// Rel fails if the two are on different Windows volumes. filepath.IsLocal would also reject the names that Windows
	// reserves, which aren't outside the root: os.Root refuses those itself.
	name, err := filepath.Rel(r.dir, absPath)
	if err != nil || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
		return "", OutsideOutputRootErr{Path: absPath, Root: r.dir, Template: template}
	}

	return name, nil
}

// nameRefusal turns os.Root's escape error into an OutsideOutputRootErr, and returns any other err, or nil, as it is.
func (r *OutputRoot) nameRefusal(err error, name, template string) error {
	if !errors.Is(err, r.errEscape) {
		return err
	}

	return OutsideOutputRootErr{Err: err, Path: filepath.Join(r.dir, name), Root: r.dir, Template: template}
}

// OutsideOutputRootErr is returned when a template would write outside the output root. Path and Root are absolute.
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
