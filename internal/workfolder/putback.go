package workfolder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PutBackAll puts the normal folder of every repository back. It runs before
// the runner asks for a job. When it fails, the runner must take none, because
// a folder with a name may lie in the place of a normal one.
//
// It also shows that the folders can carry a label at all.
func PutBackAll(work string) error {
	if err := writeLabel(work, label{kind: "work"}); err != nil {
		return err
	}
	repositories, err := repositoriesIn(work)
	if err != nil {
		return err
	}
	for _, repository := range repositories {
		place := Place{
			normal:     filepath.Join(work, repository),
			repository: repository,
			named:      filepath.Join(work, kept, repository),
		}
		if err := place.settle(); err != nil {
			return err
		}
	}
	return labelAside(work)
}

// labelAside gives a place of its own to everything that a job laid next to the
// things that were set aside. Then a cleanup finds it as well.
func labelAside(work string) error {
	parent := filepath.Join(work, asideFolder)
	if there, err := exists(parent); err != nil || !there {
		return err
	}
	if err := makeAsideFolder(work); err != nil {
		return err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		place := filepath.Join(parent, entry.Name())
		if found, err := readLabel(place); err != nil {
			return err
		} else if found.kind == setAside || found.kind == toldAside {
			continue
		}
		if err := moveAside(work, "", place); err != nil {
			return err
		}
	}
	return nil
}

// RemoveSetAside removes what was set aside for this repository, or for none,
// and is at least as old as the given age. It returns what it removed.
func (p Place) RemoveSetAside(age time.Duration) (removed []string, err error) {
	parent := filepath.Join(p.work(), asideFolder)
	entries, err := readFolder(parent)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		place := filepath.Join(parent, entry.Name())
		found, readError := readLabel(place)
		if readError != nil {
			err = errors.Join(err, readError)
			continue
		}
		if found.kind != setAside && found.kind != toldAside || found.name != "" && found.name != p.repository {
			continue
		}
		// The last change of the place is the moment when the thing came in.
		info, infoError := entry.Info()
		if infoError != nil {
			err = errors.Join(err, infoError)
			continue
		}
		if time.Since(info.ModTime()) < age {
			continue
		}
		if removeError := os.RemoveAll(place); removeError != nil {
			err = errors.Join(err, removeError)
			continue
		}
		removed = append(removed, place)
	}
	return removed, err
}

// repositoriesIn finds the repositories that have a folder on this runner. It
// sets aside what lies in the place for the named folders and is no folder.
func repositoriesIn(work string) ([]string, error) {
	place := filepath.Join(work, kept)
	if err := onlyAFolder(work, "", place); err != nil {
		return nil, err
	}
	var repositories []string
	known := map[string]bool{}
	waiting, err := readFolder(place)
	if err != nil {
		return nil, err
	}
	for _, entry := range waiting {
		if !entry.IsDir() {
			if err := moveAside(work, "", filepath.Join(place, entry.Name())); err != nil {
				return nil, err
			}
			continue
		}
		known[entry.Name()] = true
		repositories = append(repositories, entry.Name())
	}
	entries, err := readFolder(work)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if known[name] || strings.HasPrefix(name, "@") {
			continue
		}
		found, err := readLabel(filepath.Join(work, name))
		if err != nil {
			return nil, err
		}
		// The folders of the runner application itself start with "_".
		inner := false
		if !strings.HasPrefix(name, "_") && entry.IsDir() {
			if inner, err = isFolder(filepath.Join(work, name, name)); err != nil {
				return nil, err
			}
		}
		if found != (label{}) || inner {
			repositories = append(repositories, name)
		}
	}
	return repositories, nil
}

// PutBack does the same for the repository of a job that starts. The runner
// application has made the working folder by then when it was missing. PutBack
// returns where the things lie that were set aside and of which no job of the
// repository was told yet.
func (p Place) PutBack() (setAside []string, err error) {
	if err := p.settle(); err != nil {
		return nil, err
	}
	// The place is empty now when there was no normal folder. Then the folder
	// that is made here becomes the normal one.
	if err := os.MkdirAll(p.workspace(), 0o755); err != nil {
		return nil, err
	}
	if err := p.settle(); err != nil {
		return nil, err
	}
	// What root made belongs to the user of the runner, also when a job was
	// stopped before it was given away.
	if err := giveToOwner(p.work(), p.workspace()); err != nil {
		return nil, err
	}
	return p.untold()
}

// settle puts the normal folder in its place, and every named folder where it
// waits. What has no valid label is set aside, and only an empty folder becomes
// a new normal one. The place stays empty when there is no normal folder.
//
// Every change is one step of the kernel, and settle begins with what it finds.
// So when it is stopped, the next one goes on.
func (p Place) settle() error {
	for _, place := range []string{filepath.Dir(p.named), p.named} {
		if err := onlyAFolder(p.work(), p.repository, place); err != nil {
			return err
		}
	}
	current, err := readLabel(p.normal)
	if err != nil {
		return err
	}
	if current != normalLabel {
		if err := p.clear(current); err != nil {
			return err
		}
		if err := p.bringNormal(); err != nil {
			return err
		}
	}
	if err := p.tidyNamed(); err != nil {
		return err
	}
	for _, folder := range []string{filepath.Dir(p.named), p.named, p.normal} {
		if there, err := exists(folder); err != nil {
			return err
		} else if there {
			if err := giveToOwner(p.work(), folder); err != nil {
				return err
			}
		}
	}
	return nil
}

// clear takes away what lies in the place of the normal folder and is not the
// normal folder. An empty folder without a label stays.
func (p Place) clear(current label) error {
	if name, err := ParseName(current.name); err == nil && current.kind == named {
		home := p.folderOf(name)
		waits, err := readLabel(home)
		if err != nil {
			return err
		}
		if waits == normalLabel {
			return exchange(p.normal, home)
		}
		if err := p.moveAsideIfThere(home); err != nil {
			return err
		}
		if err := os.MkdirAll(p.named, 0o755); err != nil {
			return err
		}
		return os.Rename(p.normal, home)
	}
	if empty, err := p.isEmpty(); err != nil || empty {
		return err
	}
	return p.moveAsideIfThere(p.normal)
}

// bringNormal brings the normal folder to its place when it waits somewhere
// else. When there is none, an empty folder becomes the normal one.
func (p Place) bringNormal() error {
	if current, err := readLabel(p.normal); err != nil || current == normalLabel {
		return err
	}
	entries, err := readFolder(p.named)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		folder := filepath.Join(p.named, entry.Name())
		if found, err := readLabel(folder); err != nil {
			return err
		} else if found != normalLabel {
			continue
		}
		// Only an empty folder can lie in the place now, and only an empty one
		// is removed here.
		for _, old := range []string{p.workspace(), p.normal} {
			if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return os.Rename(folder, p.normal)
	}
	if there, err := exists(p.normal); err != nil || !there {
		return err
	}
	return writeLabel(p.normal, normalLabel)
}

// tidyNamed sets everything aside that lies among the named folders and is none
// of them, and removes what is unfinished.
func (p Place) tidyNamed() error {
	entries, err := readFolder(p.named)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		folder := filepath.Join(p.named, entry.Name())
		found, err := readLabel(folder)
		if err != nil {
			return err
		}
		if found != normalLabel && strings.HasPrefix(entry.Name(), unfinishedStart) {
			continue
		}
		if found.kind == named {
			if name, err := ParseName(found.name); err == nil && name.folder == entry.Name() {
				continue
			}
		}
		if err := moveAside(p.work(), p.repository, folder); err != nil {
			return err
		}
	}
	return p.removeUnfinished()
}

// isEmpty says whether the place of the normal folder holds nothing but an empty
// working folder, as the runner application makes it.
func (p Place) isEmpty() (bool, error) {
	if folder, err := isFolder(p.normal); err != nil || !folder {
		return false, err
	}
	entries, err := os.ReadDir(p.normal)
	if err != nil || len(entries) == 0 {
		return err == nil, err
	}
	if len(entries) > 1 || entries[0].Name() != p.repository || !entries[0].IsDir() {
		return false, nil
	}
	inside, err := os.ReadDir(p.workspace())
	return err == nil && len(inside) == 0, err
}

// moveAsideIfThere moves what lies at a path to a place where no job gets it.
func (p Place) moveAsideIfThere(path string) error {
	if there, err := exists(path); err != nil || !there {
		return err
	}
	return moveAside(p.work(), p.repository, path)
}

// onlyAFolder sets aside what lies at a path and is no folder.
func onlyAFolder(work, repository, path string) error {
	if there, err := exists(path); err != nil || !there {
		return err
	}
	if folder, err := isFolder(path); err != nil || folder {
		return err
	}
	return moveAside(work, repository, path)
}

// moveAside moves what lies at a path to a new folder of its own, where no job
// gets it. Nothing in it is lost.
func moveAside(work, repository, path string) error {
	if err := makeAsideFolder(work); err != nil {
		return err
	}
	parent := filepath.Join(work, asideFolder)
	place, err := os.MkdirTemp(parent, repository+"-")
	if err != nil {
		return err
	}
	if err := os.Chmod(place, 0o755); err != nil {
		return err
	}
	if err := giveToOwner(work, place); err != nil {
		return err
	}
	if err := writeLabel(place, label{kind: setAside, name: repository}); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(place, filepath.Base(path)))
}

// makeAsideFolder makes the folder for what is set aside. Something else that a
// job left at its place is set aside as well.
func makeAsideFolder(work string) error {
	parent := filepath.Join(work, asideFolder)
	if folder, err := isFolder(parent); err != nil || folder {
		return err
	}
	stray, err := exists(parent)
	if err != nil {
		return err
	}
	folder, err := os.MkdirTemp(work, asideFolder+"-")
	if err != nil {
		return err
	}
	if err := os.Chmod(folder, 0o755); err != nil {
		return err
	}
	if err := giveToOwner(work, folder); err != nil {
		return err
	}
	if !stray {
		return os.Rename(folder, parent)
	}
	if err := exchange(parent, folder); err != nil {
		return err
	}
	return moveAside(work, "", folder)
}

// untold returns the places of what was set aside and not told yet, and notes
// that they are told now.
func (p Place) untold() ([]string, error) {
	parent := filepath.Join(p.work(), asideFolder)
	if folder, err := isFolder(parent); err != nil || !folder {
		return nil, err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, err
	}
	var places []string
	for _, entry := range entries {
		place := filepath.Join(parent, entry.Name())
		found, err := readLabel(place)
		if err != nil {
			return nil, err
		}
		if found.kind != setAside || found.name != "" && found.name != p.repository {
			continue
		}
		if err := writeLabel(place, label{kind: toldAside, name: found.name}); err != nil {
			return nil, err
		}
		places = append(places, place)
	}
	return places, nil
}
