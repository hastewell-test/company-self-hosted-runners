// Package chain gives the jobs of one chain the same working folder on one
// runner.
//
// The runner application keeps the working folder of a repository at
// <work>/<repository>/<repository>. The folder of a chain takes the place of
// the folder above it, <work>/<repository>. So it holds the working folder and
// everything that a job lays next to it, and the path of the working folder
// stays the same.
//
// A folder comes to its place by an exchange with the folder that lies there.
// The kernel does it in one step, so a job that ends in the middle never
// leaves a place empty.
package chain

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
	// kept is the folder inside <work> where the folders of the chains lie
	// while no job uses them.
	kept = "_chains"
	// marker is the file in the folder of a chain that holds the name of the
	// chain. The normal folder has none.
	marker = ".chain"
	// unfinishedStart is how the name of a folder starts that is not complete.
	unfinishedStart = ".unfinished-"
	// longestName is the longest name of a file that Linux allows.
	longestName = 255
)

// Name is the checked name of a chain.
type Name struct {
	given  string
	folder string
}

// ParseName checks the name of a chain. Every name is allowed that fits into
// the name of a folder after its special characters are written in the form of
// a web address, such as %2F for a slash.
func ParseName(given string) (Name, error) {
	if given == "" {
		return Name{}, errors.New("the name of the chain is empty")
	}
	folder := url.PathEscape(given)
	// The names "." and "..", and the names that this package uses itself,
	// start with a dot.
	if strings.HasPrefix(folder, ".") {
		folder = "%2E" + folder[1:]
	}
	if len(folder) > longestName {
		return Name{}, fmt.Errorf("the name of the chain is too long: %q", given)
	}
	return Name{given: given, folder: folder}, nil
}

// Place is the place of the working folder of one repository on a runner.
type Place struct {
	// normal is the folder above the working folder.
	normal string
	// workspace is the name of the working folder inside it.
	workspace string
	// chains is the folder with the chains of the repository.
	chains string
}

// PlaceOf finds the place from the path of the working folder.
func PlaceOf(workspace string) (Place, error) {
	normal := filepath.Dir(workspace)
	repository := filepath.Base(workspace)
	if !filepath.IsAbs(workspace) || repository == "/" || filepath.Base(normal) != repository {
		return Place{}, fmt.Errorf("the working folder %q does not lie at <folder>/<repository>/<repository>, as the runner application lays it out", workspace)
	}
	return Place{normal: normal, workspace: repository, chains: filepath.Join(filepath.Dir(normal), kept, repository)}, nil
}

// Use puts the folder of the chain at the place of the working folder, and
// makes it when the chain is new.
func (p Place) Use(name Name) error {
	current, err := readMarker(p.normal)
	if err != nil {
		return err
	}
	if current == name.given {
		return nil
	}
	if current != "" {
		return fmt.Errorf("this job already uses the chain %q, and a job uses one chain only", current)
	}
	folder := p.folderOf(name)
	if err := p.makeIfNew(name); err != nil {
		return err
	}
	if err := expectMarker(folder, name.given); err != nil {
		return err
	}
	return exchange(p.normal, folder)
}

// PutBack puts the normal folder back at its place, when the folder of a
// chain lies there.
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

// Remove removes the folder of a chain with everything in it. A chain that
// does not exist is no error, because the result is the same.
func (p Place) Remove(name Name) error {
	current, err := readMarker(p.normal)
	if err != nil {
		return err
	}
	if current == name.given {
		return fmt.Errorf("this job uses the chain %q, so its folder cannot be removed now", current)
	}
	// The folder moves away in one step first, so that a part of it that is
	// left is never taken for the chain.
	if err := p.moveAway(name); err != nil {
		return err
	}
	return p.removeUnfinished()
}

func (p Place) folderOf(name Name) string {
	return filepath.Join(p.chains, name.folder)
}

// makeIfNew makes the folder of a chain that does not exist yet. It is made
// under another name and moved to its place when it is complete.
func (p Place) makeIfNew(name Name) error {
	folder := p.folderOf(name)
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := p.makeChains(); err != nil {
		return err
	}
	unfinished, err := p.unfinished()
	if err != nil {
		return err
	}
	workspace := filepath.Join(unfinished, p.workspace)
	if err := os.Mkdir(workspace, 0o755); err != nil {
		return err
	}
	mark := filepath.Join(unfinished, marker)
	if err := os.WriteFile(mark, []byte(name.given), 0o644); err != nil {
		return err
	}
	if err := p.giveToOwner(unfinished, workspace, mark); err != nil {
		return err
	}
	return os.Rename(unfinished, folder)
}

// makeChains makes the folder with the chains of the repository.
func (p Place) makeChains() error {
	if err := os.MkdirAll(p.chains, 0o755); err != nil {
		return err
	}
	return p.giveToOwner(filepath.Dir(p.chains), p.chains)
}

// moveAway moves the folder of a chain into an unfinished folder, if the chain
// exists.
func (p Place) moveAway(name Name) error {
	folder := p.folderOf(name)
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	unfinished, err := p.unfinished()
	if err != nil {
		return err
	}
	return os.Rename(folder, filepath.Join(unfinished, name.folder))
}

// unfinished makes a folder for something that is not complete. No chain has
// such a name.
func (p Place) unfinished() (string, error) {
	folder, err := os.MkdirTemp(p.chains, unfinishedStart)
	if err != nil {
		return "", err
	}
	return folder, os.Chmod(folder, 0o755)
}

// removeUnfinished removes every unfinished folder, also one that an earlier
// job left when it was stopped.
func (p Place) removeUnfinished() error {
	entries, err := os.ReadDir(p.chains)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), unfinishedStart) {
			if err := os.RemoveAll(filepath.Join(p.chains, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// giveToOwner gives the paths to the owner of the normal folder. In a job
// container the steps run as root, and the next job on the runner does not.
func (p Place) giveToOwner(paths ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	var owner unix.Stat_t
	if err := unix.Stat(filepath.Dir(p.normal), &owner); err != nil {
		return &fs.PathError{Op: "stat", Path: filepath.Dir(p.normal), Err: err}
	}
	for _, path := range paths {
		if err := os.Lchown(path, int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	return nil
}

// readMarker reads which chain a folder belongs to. The normal folder belongs
// to none.
func readMarker(folder string) (string, error) {
	content, err := os.ReadFile(filepath.Join(folder, marker))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(content), err
}

// expectMarker fails when a folder belongs to another chain than it should.
// Only a change from outside can lead there, and a guess could mix the files
// of two chains.
func expectMarker(folder, expected string) error {
	found, err := readMarker(folder)
	if err != nil {
		return err
	}
	if found != expected {
		return fmt.Errorf("the folder %s should belong to %s and belongs to %s, so the working folders are mixed up; remove the folder to go on", folder, describe(expected), describe(found))
	}
	return nil
}

// describe names a chain, or the normal folder, in a message.
func describe(chain string) string {
	if chain == "" {
		return "the jobs without a chain"
	}
	return fmt.Sprintf("the chain %q", chain)
}

// exchange lets two folders change their places in one step.
func exchange(one, other string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, one, unix.AT_FDCWD, other, unix.RENAME_EXCHANGE); err != nil {
		return fmt.Errorf("exchange %s and %s: %w", one, other, err)
	}
	return nil
}
