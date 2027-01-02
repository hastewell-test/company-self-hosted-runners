// Package workfolder gives a job the working folder that it asks for by a
// name. Every job that asks for the same name on the same runner gets the same
// folder.
//
// The runner application keeps the working folder of a repository at
// <work>/<repository>/<repository>. A named folder takes the place of the
// folder above it, <work>/<repository>. So it holds the working folder and
// everything that a job lays next to it, and the path of the working folder
// stays the same.
//
// A named folder comes to this place by an exchange with the folder that lies
// there. The kernel does it in one step, so a job that ends in the middle
// never leaves the place empty.
package workfolder

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	// kept is the folder inside <work> where the named folders lie while no
	// job uses them.
	kept = "_named"
	// marker is the file in a named folder that holds its name. The normal
	// folder has none.
	marker = ".work-folder"
	// unfinishedStart is how the name of a folder starts that is not complete.
	unfinishedStart = ".unfinished-"
	// longestName is the longest name of a file that Linux allows.
	longestName = 255
)

// Name is the checked name of a folder.
type Name struct {
	given string
	// folder is the name of the folder on the disk.
	folder string
}

// ParseName checks a name. Every name is allowed that fits into the name of a
// folder after its special characters are written in the form of a web address,
// such as %2F for a slash.
func ParseName(given string) (Name, error) {
	if given == "" {
		return Name{}, errors.New("the name of the folder is empty")
	}
	folder := url.PathEscape(given)
	// The names "." and "..", and the names that this package uses itself,
	// start with a dot.
	if strings.HasPrefix(folder, ".") {
		folder = "%2E" + folder[1:]
	}
	if len(folder) > longestName {
		return Name{}, fmt.Errorf("the name of the folder is too long: %q", given)
	}
	return Name{given: given, folder: folder}, nil
}

// Place is the place of the working folder of one repository on a runner.
type Place struct {
	// normal is the folder above the working folder.
	normal string
	// repository is the name of the working folder inside it.
	repository string
	// named is the folder with the named folders of the repository.
	named string
}

// PlaceOf finds the place from the path of the working folder.
func PlaceOf(workspace string) (Place, error) {
	normal := filepath.Dir(workspace)
	repository := filepath.Base(workspace)
	if !filepath.IsAbs(workspace) || repository == "/" || filepath.Base(normal) != repository {
		return Place{}, fmt.Errorf("the working folder %q does not lie at <folder>/<repository>/<repository>, as the runner application lays it out", workspace)
	}
	return Place{normal: normal, repository: repository, named: filepath.Join(filepath.Dir(normal), kept, repository)}, nil
}

// Use puts the named folder in the place of the working folder, and makes it
// when it is new.
func (p Place) Use(name Name) error {
	current, err := readMarker(p.normal)
	if err != nil {
		return err
	}
	if current == name.given {
		return nil
	}
	if current != "" {
		return fmt.Errorf("this job already works in the folder %q, and a job uses one named folder only", current)
	}
	if err := p.makeIfNew(name); err != nil {
		return err
	}
	folder := p.folderOf(name)
	if err := expectMarker(folder, name.given); err != nil {
		return err
	}
	return exchange(p.normal, folder)
}

// PutBack puts the normal folder back in its place, when a named one lies
// there.
func (p Place) PutBack() error {
	current, err := readMarker(p.normal)
	if err != nil || current == "" {
		return err
	}
	name, err := ParseName(current)
	if err != nil {
		return err
	}
	folder := p.folderOf(name)
	if err := expectMarker(folder, ""); err != nil {
		return err
	}
	return exchange(p.normal, folder)
}

// Remove removes a named folder with everything in it. A folder that does not
// exist is no error, because the result is the same.
func (p Place) Remove(name Name) error {
	current, err := readMarker(p.normal)
	if err != nil {
		return err
	}
	if current == name.given {
		return fmt.Errorf("this job works in the folder %q, so the folder cannot be removed now", current)
	}
	// The folder moves away in one step first, so that a part of it that is
	// left is never taken for the folder.
	if err := p.moveAway(name); err != nil {
		return err
	}
	return p.removeUnfinished()
}

// folderOf is where a named folder lies while no job uses it. While a job uses
// it, the normal folder lies there.
func (p Place) folderOf(name Name) string {
	return filepath.Join(p.named, name.folder)
}

// makeIfNew makes a named folder that does not exist yet. It is made under
// another name and moved to its place when it is complete.
func (p Place) makeIfNew(name Name) error {
	folder := p.folderOf(name)
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(p.named, 0o755); err != nil {
		return err
	}
	unfinished, err := p.makeUnfinished()
	if err != nil {
		return err
	}
	workspace := filepath.Join(unfinished, p.repository)
	if err := os.Mkdir(workspace, 0o755); err != nil {
		return err
	}
	mark := filepath.Join(unfinished, marker)
	if err := os.WriteFile(mark, []byte(name.given), 0o644); err != nil {
		return err
	}
	if err := p.giveToOwner(filepath.Dir(p.named), p.named, unfinished, workspace, mark); err != nil {
		return err
	}
	return os.Rename(unfinished, folder)
}

// moveAway moves a named folder into an unfinished one, if it exists.
func (p Place) moveAway(name Name) error {
	folder := p.folderOf(name)
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	unfinished, err := p.makeUnfinished()
	if err != nil {
		return err
	}
	return os.Rename(folder, filepath.Join(unfinished, name.folder))
}

// makeUnfinished makes a folder for something that is not complete. No named
// folder has such a name on the disk.
func (p Place) makeUnfinished() (string, error) {
	folder, err := os.MkdirTemp(p.named, unfinishedStart)
	if err != nil {
		return "", err
	}
	return folder, os.Chmod(folder, 0o755)
}

// removeUnfinished removes every unfinished folder, also one that an earlier
// job left when it was stopped.
func (p Place) removeUnfinished() error {
	entries, err := os.ReadDir(p.named)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), unfinishedStart) {
			if err := os.RemoveAll(filepath.Join(p.named, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// giveToOwner gives the paths to the user of the runner, who owns <work>. In a
// job container the steps run as root, and the next job on the runner does
// not.
func (p Place) giveToOwner(paths ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	work := filepath.Dir(p.normal)
	var owner unix.Stat_t
	if err := unix.Stat(work, &owner); err != nil {
		return &fs.PathError{Op: "stat", Path: work, Err: err}
	}
	for _, path := range paths {
		if err := os.Lchown(path, int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	return nil
}

// readMarker reads the name of a folder. The normal folder has none.
func readMarker(folder string) (string, error) {
	content, err := os.ReadFile(filepath.Join(folder, marker))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(content), err
}

// expectMarker fails when a folder has another name than it should. Only a
// change from outside can lead there, and a guess could mix up the files of
// two folders.
func expectMarker(folder, expected string) error {
	found, err := readMarker(folder)
	if err != nil {
		return err
	}
	if found != expected {
		return fmt.Errorf("the folders of this runner are mixed up: %s should be %s and is %s; look at it and remove what is not needed", folder, describe(expected), describe(found))
	}
	return nil
}

// describe names a folder in a message.
func describe(name string) string {
	if name == "" {
		return "the normal folder"
	}
	return fmt.Sprintf("the folder %q", name)
}

// exchange lets two folders change their places in one step.
func exchange(one, other string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, one, unix.AT_FDCWD, other, unix.RENAME_EXCHANGE); err != nil {
		return fmt.Errorf("exchange %s and %s: %w", one, other, err)
	}
	return nil
}
