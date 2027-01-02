package workfolder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// PutBackAll puts the normal folder of every repository back that it recognizes.
// It runs before the runner asks for a job. When it fails, the runner must take
// none, because a folder with a name may lie in the place of a normal one.
//
// It also shows that the folders can carry a label at all.
func PutBackAll(work string) error {
	if err := writeLabel(work, label{kind: whole}); err != nil {
		return err
	}
	repositories, err := repositoriesIn(work)
	if err != nil {
		return err
	}
	for _, repository := range repositories {
		if err := placeIn(work, repository).settle(); err != nil {
			return err
		}
	}
	return labelAside(work)
}

// labelAside gives a place of its own to everything that lies where things are
// set aside and has none. A job laid it there, or moveAside was stopped. Then a
// job is told, and a cleanup finds it as well.
func labelAside(work string) error {
	// A name like this is left when makeAsideFolder was stopped.
	entries, err := readFolder(work)
	if err != nil {
		return err
	}
	var without []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), asideFolder+"-") {
			without = append(without, filepath.Join(work, entry.Name()))
		}
	}
	parent := filepath.Join(work, asideFolder)
	if there, err := exists(parent); err != nil {
		return err
	} else if there {
		if err := makeAsideFolder(work); err != nil {
			return err
		}
	}
	places, err := readFolder(parent)
	if err != nil {
		return err
	}
	for _, entry := range places {
		place := filepath.Join(parent, entry.Name())
		if found, err := readLabel(place); err != nil {
			return err
		} else if found.kind != setAside && found.kind != toldAside {
			without = append(without, place)
		}
	}
	for _, path := range without {
		// An empty folder is only a leftover. This removes no other one.
		if unix.Rmdir(path) == nil {
			continue
		}
		if err := moveAside(work, "", path); err != nil {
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
		if found.kind != setAside && found.kind != toldAside || found.repository != "" && found.repository != p.repository {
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
// sets aside what lies in the place for the named folders and belongs to none.
func repositoriesIn(work string) ([]string, error) {
	waiting := filepath.Join(work, kept)
	if err := onlyAFolder(work, "", waiting); err != nil {
		return nil, err
	}
	var repositories []string
	known := map[string]bool{}
	for _, parent := range []string{work, waiting} {
		entries, err := readFolder(parent)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if known[name] {
				continue
			}
			is, err := placeIn(work, name).isOfARepository()
			if err != nil {
				return nil, err
			}
			if is {
				known[name] = true
				repositories = append(repositories, name)
			} else if parent == waiting {
				if err := moveAside(work, "", filepath.Join(waiting, name)); err != nil {
					return nil, err
				}
			}
		}
	}
	return repositories, nil
}

// isOfARepository says whether the place belongs to a repository. The folders of
// this package itself start with "@", and the ones of the runner application with
// "_".
func (p Place) isOfARepository() (bool, error) {
	if strings.HasPrefix(p.repository, "@") {
		return false, nil
	}
	// Only the folder of a repository gets a label. When it is the label of
	// another repository, a job moved the folder here, and it must go.
	if current, err := readLabel(p.normal); err != nil || current != (label{}) {
		return err == nil, err
	}
	waiting, err := isFolder(p.named)
	if err != nil {
		return false, err
	}
	empty := false
	if waiting {
		entries, err := os.ReadDir(p.named)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if found, err := readLabel(filepath.Join(p.named, entry.Name())); err != nil {
				return false, err
			} else if found == p.normalLabel() || p.isNamed(found) {
				return true, nil
			}
		}
		empty = len(entries) == 0
	}
	if strings.HasPrefix(p.repository, "_") {
		return false, nil
	}
	// An empty folder is left when the last named folder was removed.
	if empty {
		return true, nil
	}
	if folder, err := isFolder(p.normal); err != nil || !folder {
		return false, err
	}
	// The runner application makes the working folder there, and a job can have
	// left something else in its place.
	return exists(p.workspace())
}

// PutBack does the same for the repository of a job that starts. The runner
// application has made the working folder by then when it was missing. PutBack
// returns the places of the things that were set aside and of which no job of the
// repository was told yet.
func (p Place) PutBack() (places []string, err error) {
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
// waits. What has no valid label of this repository is set aside, and only an
// empty folder becomes a new normal one. The place stays empty when there is no
// normal folder.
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
	if current != p.normalLabel() {
		if err := p.clear(current); err != nil {
			return err
		}
		if err := p.bringNormal(); err != nil {
			return err
		}
	}
	if err := onlyAFolder(p.work(), p.repository, p.workspace()); err != nil {
		return err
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
	if name, err := ParseName(current.name); err == nil && p.isNamed(current) {
		home := p.folderOf(name)
		waits, err := readLabel(home)
		if err != nil {
			return err
		}
		if waits == p.normalLabel() {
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
	if current, err := readLabel(p.normal); err != nil || current == p.normalLabel() {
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
		} else if found != p.normalLabel() {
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
	return writeLabel(p.normal, p.normalLabel())
}

// tidyNamed brings every named folder to the place where it waits. It sets
// everything aside that lies there and is none, and removes what is unfinished.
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
		if name, err := ParseName(found.name); err == nil && p.isNamed(found) {
			if err := p.bringHome(folder, name); err != nil {
				return err
			}
			continue
		}
		if found != p.normalLabel() && strings.HasPrefix(entry.Name(), unfinishedStart) {
			continue
		}
		if err := moveAside(p.work(), p.repository, folder); err != nil {
			return err
		}
	}
	return p.removeUnfinished()
}

// bringHome moves a named folder to the place where it waits. When another
// folder of the repository lies there already, the folder is set aside.
func (p Place) bringHome(folder string, name Name) error {
	// A link in the place of the working folder could lead a job into another
	// folder.
	if err := onlyAFolder(p.work(), p.repository, filepath.Join(folder, p.repository)); err != nil {
		return err
	}
	home := p.folderOf(name)
	if folder == home {
		return nil
	}
	if waits, err := readLabel(home); err != nil {
		return err
	} else if waits == p.normalLabel() || p.isNamed(waits) {
		return moveAside(p.work(), p.repository, folder)
	}
	if err := p.moveAsideIfThere(home); err != nil {
		return err
	}
	return os.Rename(folder, home)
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
// gets it. Nothing in it is lost. A label on it says to which repository it
// belongs, and otherwise it belongs to the given one.
func moveAside(work, repository, path string) error {
	if found, err := readLabel(path); err != nil {
		return err
	} else if found.repository != "" {
		repository = found.repository
	}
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
	if err := os.Rename(path, filepath.Join(place, filepath.Base(path))); err != nil {
		// Otherwise every try would leave an empty place.
		return errors.Join(err, os.Remove(place))
	}
	// Without the label, labelAside finds it the next time.
	return writeLabel(place, label{kind: setAside, repository: repository})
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
		if found.kind != setAside || found.repository != "" && found.repository != p.repository {
			continue
		}
		if err := writeLabel(place, label{kind: toldAside, repository: found.repository}); err != nil {
			return nil, err
		}
		places = append(places, place)
	}
	return places, nil
}
