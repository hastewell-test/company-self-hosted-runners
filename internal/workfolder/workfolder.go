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
// A named folder comes to this place by an exchange with the normal folder. The
// kernel does it in one step, so a job that ends in the middle never leaves the
// place empty.
//
// The content of these folders belongs to the jobs. So what a folder is stands
// in a label on the folder itself, and not in its content. A folder without a
// valid label is given to no job, unless it is empty.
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
	// job uses them. No repository can have a name with an @, so this name is
	// free.
	kept = "@named"
	// asideFolder is the folder inside <work> for what is set aside.
	asideFolder = "@set-aside"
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
	return placeIn(filepath.Dir(normal), repository), nil
}

// placeIn is the place of a repository inside <work>.
func placeIn(work, repository string) Place {
	return Place{
		normal:     filepath.Join(work, repository),
		repository: repository,
		named:      filepath.Join(work, kept, repository),
	}
}

// Use puts the named folder in the place of the working folder, and makes it
// when it is new.
func (p Place) Use(name Name) error {
	current, err := readLabel(p.normal)
	if err != nil {
		return err
	}
	switch {
	case current == p.namedLabel(name):
		return nil
	case p.isNamed(current):
		return fmt.Errorf("this job already works in the folder %q, and a job uses one named folder only", current.name)
	case current != p.normalLabel():
		return mixedUp(p.normal)
	}
	if err := p.makeIfNew(name); err != nil {
		return err
	}
	if waits, err := readLabel(p.folderOf(name)); err != nil {
		return err
	} else if waits != p.namedLabel(name) {
		return mixedUp(p.folderOf(name))
	}
	// An earlier job may have removed the working folder itself.
	workspace := filepath.Join(p.folderOf(name), p.repository)
	if there, err := exists(workspace); err != nil {
		return err
	} else if !there {
		if err := os.Mkdir(workspace, 0o755); err != nil {
			return err
		}
		if err := giveToOwner(p.work(), workspace); err != nil {
			return err
		}
	}
	return exchange(p.normal, p.folderOf(name))
}

// Remove removes a named folder with everything in it. A folder that does not
// exist is no error, because the result is the same.
func (p Place) Remove(name Name) error {
	current, err := readLabel(p.normal)
	if err != nil {
		return err
	}
	if current == p.namedLabel(name) {
		return fmt.Errorf("this job works in the folder %q, so the folder cannot be removed now", current.name)
	}
	if there, err := exists(p.folderOf(name)); err != nil || !there {
		return err
	}
	if waits, err := readLabel(p.folderOf(name)); err != nil {
		return err
	} else if waits != p.namedLabel(name) {
		return mixedUp(p.folderOf(name))
	}
	// The folder moves away in one step first, so that a part of it that is
	// left is never taken for the folder.
	unfinished, err := p.makeUnfinished()
	if err != nil {
		return err
	}
	if err := os.Rename(p.folderOf(name), filepath.Join(unfinished, name.folder)); err != nil {
		return err
	}
	return p.removeUnfinished()
}

// mixedUp is the error for a folder that is not what its place says.
func mixedUp(folder string) error {
	return fmt.Errorf("the folders of this repository on this runner are mixed up: %s has no label that fits; the next job sets it aside", folder)
}

// folderOf is where a named folder lies while no job uses it. While a job uses
// it, the normal folder lies there.
func (p Place) folderOf(name Name) string {
	return filepath.Join(p.named, name.folder)
}

// workspace is the working folder itself.
func (p Place) workspace() string {
	return filepath.Join(p.normal, p.repository)
}

// work is the folder that holds everything.
func (p Place) work() string {
	return filepath.Dir(p.normal)
}

// makeIfNew makes a named folder that does not exist yet. It is made under
// another name and moved to its place when it is complete.
func (p Place) makeIfNew(name Name) error {
	if there, err := exists(p.folderOf(name)); err != nil || there {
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
	if err := writeLabel(unfinished, p.namedLabel(name)); err != nil {
		return err
	}
	if err := giveToOwner(p.work(), filepath.Dir(p.named), p.named, unfinished, workspace); err != nil {
		return err
	}
	return os.Rename(unfinished, p.folderOf(name))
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
	entries, err := readFolder(p.named)
	if err != nil {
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
func giveToOwner(work string, paths ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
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

// exists says whether something lies at a path.
func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// isFolder says whether a folder lies at a path. A link to a folder is none.
func isFolder(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.IsDir(), err
}

// readFolder reads a folder that may be missing.
func readFolder(path string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

// exchange lets two folders change their places in one step.
func exchange(one, other string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, one, unix.AT_FDCWD, other, unix.RENAME_EXCHANGE); err != nil {
		return fmt.Errorf("exchange %s and %s: %w", one, other, err)
	}
	return nil
}
