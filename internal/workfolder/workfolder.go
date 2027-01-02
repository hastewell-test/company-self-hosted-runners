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
	// job uses them. No repository can have a name with an @, so this name is
	// free.
	kept = "@named"
	// unfinishedStart is how the name of a folder starts that is not complete.
	unfinishedStart = ".unfinished-"
	// longestName is the longest name of a file that Linux allows.
	longestName = 255

	// asideFolder is the folder inside <work> for what PutBack sets aside.
	asideFolder = "@set-aside"

	// While a job uses a named folder, the normal folder lies where the named
	// one lay. So the place of the normal folder says which folder is in use,
	// and the normal folder is found by normalMarker. A job can empty the
	// folder that it uses, but that does not touch this marker.
	normalMarker = ".normal-folder"
	// nameMarker lies in every named folder and holds its name for a person.
	// It is the second sign: a folder with it is never taken for the normal
	// one, and a folder that waits without any sign is in doubt.
	nameMarker = ".work-folder"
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
	current, err := p.inUse()
	if err != nil {
		return err
	}
	if current == name {
		return nil
	}
	if current != (Name{}) {
		return fmt.Errorf("this job already works in the folder %q, and a job uses one named folder only", current.given)
	}
	if err := p.makeIfNew(name); err != nil {
		return err
	}
	if err := p.mark(p.normal, normalMarker, ""); err != nil {
		return err
	}
	return exchange(p.normal, p.folderOf(name))
}

// PutBack gives the next job its normal folder, and repairs what a job left
// that was stopped in the middle of this command. It runs as root on a runner.
//
// When the signs of the folders do not fit together, no folder is guessed to
// be the normal one. Every folder in doubt is set aside, and the job gets a new
// and empty one. PutBack then returns where the others lie. It does not stop
// the job, because the runner application goes on with some steps of a job
// that was stopped here, and they would work in the folder in doubt.
func (p Place) PutBack() (setAside string, err error) {
	current, doubtful, err := p.look()
	if err != nil {
		return "", err
	}
	if current != (Name{}) {
		if err := p.exchangeBack(current); err != nil {
			return "", err
		}
	}
	if len(doubtful) > 0 {
		if setAside, err = p.setAside(doubtful); err != nil {
			return "", err
		}
	}
	// A job that was stopped may have left this file, also as root.
	if err := removeFile(filepath.Join(p.normal, normalMarker)); err != nil {
		return "", err
	}
	// What root made belongs to the user of the runner, also when a job was
	// stopped before it was given away.
	for _, folder := range []string{filepath.Dir(p.named), p.named, p.normal, filepath.Join(p.normal, p.repository)} {
		if there, err := exists(folder); err != nil {
			return "", err
		} else if there {
			if err := p.giveToOwner(folder); err != nil {
				return "", err
			}
		}
	}
	return setAside, p.removeUnfinished()
}

// Remove removes a named folder with everything in it. A folder that does not
// exist is no error, because the result is the same.
func (p Place) Remove(name Name) error {
	current, err := p.inUse()
	if err != nil {
		return err
	}
	if current == name {
		return fmt.Errorf("this job works in the folder %q, so the folder cannot be removed now", current.given)
	}
	if there, err := exists(p.folderOf(name)); err != nil || !there {
		return err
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

// inUse finds the named folder that lies in the place of the working folder.
// It is the empty name when the normal folder lies there. It fails when a
// folder is in doubt, which only a change by the job itself can bring about.
func (p Place) inUse() (Name, error) {
	current, doubtful, err := p.look()
	if err != nil {
		return Name{}, err
	}
	if len(doubtful) > 0 {
		return Name{}, fmt.Errorf("the folders of this repository on this runner are mixed up, because the files %s and %s do not say what these are: %s; the next job sets them aside", normalMarker, nameMarker, strings.Join(doubtful, ", "))
	}
	return current, nil
}

// look reads the signs of the folders. It finds the named folder that is in
// use, which is the empty name when there is none, and the paths of the folders
// of which the signs do not say what they are.
func (p Place) look() (current Name, doubtful []string, err error) {
	// A job can leave something else where only folders belong, such as a file.
	// It must not stop the start of the next job, so it is in doubt as well.
	for _, place := range []string{filepath.Dir(p.named), p.named} {
		if info, err := os.Lstat(place); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return Name{}, nil, err
		} else if !info.IsDir() {
			return Name{}, []string{p.normal, place}, nil
		}
	}
	entries, err := os.ReadDir(p.named)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Name{}, nil, err
	}
	var normal, unmarked []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), unfinishedStart) {
			continue
		}
		folder := filepath.Join(p.named, entry.Name())
		if !entry.IsDir() {
			unmarked = append(unmarked, folder)
			continue
		}
		if there, err := exists(filepath.Join(folder, normalMarker)); err != nil {
			return Name{}, nil, err
		} else if there {
			normal = append(normal, folder)
			continue
		}
		if there, err := exists(filepath.Join(folder, nameMarker)); err != nil {
			return Name{}, nil, err
		} else if !there {
			unmarked = append(unmarked, folder)
		}
	}
	if len(normal) == 1 {
		folder := filepath.Base(normal[0])
		given, err := url.PathUnescape(folder)
		return Name{given: given, folder: folder}, unmarked, err
	}
	named, err := exists(filepath.Join(p.normal, nameMarker))
	if err != nil {
		return Name{}, nil, err
	}
	if !named && len(normal) == 0 && len(unmarked) == 0 {
		return Name{}, nil, nil
	}
	// The folder in use is the first one that PutBack sets aside. So a stop in
	// the middle never leaves it alone, without a sign that it is in doubt.
	return Name{}, append([]string{p.normal}, append(normal, unmarked...)...), nil
}

// exchangeBack puts the normal folder back and the named one where it waits.
func (p Place) exchangeBack(current Name) error {
	// The job may have removed the sign of its folder with the other files. It
	// is written only then, because a full disk must not stop this.
	marked, err := exists(filepath.Join(p.normal, nameMarker))
	if err != nil {
		return err
	}
	if !marked {
		if err := p.mark(p.normal, nameMarker, current.given); err != nil {
			return err
		}
	}
	if err := removeFile(filepath.Join(p.normal, normalMarker)); err != nil {
		return err
	}
	return exchange(p.normal, p.folderOf(current))
}

// setAside moves folders to a place where no job gets them, and returns this
// place. When the normal folder is among them, it makes a new one.
func (p Place) setAside(folders []string) (string, error) {
	parent := filepath.Join(filepath.Dir(p.normal), asideFolder)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	place, err := os.MkdirTemp(parent, p.repository+"-")
	if err != nil {
		return "", err
	}
	for _, folder := range folders {
		name := filepath.Base(folder)
		if folder == p.normal {
			// No named folder has a name on the disk that starts with a dot.
			name = ".in-use"
		}
		if err := os.Rename(folder, filepath.Join(place, name)); err != nil {
			return "", err
		}
	}
	workspace := filepath.Join(p.normal, p.repository)
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return "", err
	}
	return place, p.giveToOwner(parent, place)
}

// folderOf is where a named folder lies while no job uses it. While a job uses
// it, the normal folder lies there.
func (p Place) folderOf(name Name) string {
	return filepath.Join(p.named, name.folder)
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
	if err := p.mark(unfinished, nameMarker, name.given); err != nil {
		return err
	}
	if err := p.giveToOwner(filepath.Dir(p.named), p.named, unfinished, workspace); err != nil {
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

// mark puts a marker into a folder.
func (p Place) mark(folder, marker, content string) error {
	file := filepath.Join(folder, marker)
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		return err
	}
	return p.giveToOwner(file)
}

// exists says whether something lies at a path.
func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// removeFile removes a file that may be missing.
func removeFile(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// exchange lets two folders change their places in one step.
func exchange(one, other string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, one, unix.AT_FDCWD, other, unix.RENAME_EXCHANGE); err != nil {
		return fmt.Errorf("exchange %s and %s: %w", one, other, err)
	}
	return nil
}
