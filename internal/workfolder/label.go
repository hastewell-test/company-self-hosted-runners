package workfolder

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// labelName is the extended attribute of a folder that holds its label. A job
// that empties the folder does not touch it.
const labelName = "user.work-folder"

// The kinds of labels.
const (
	// normal is the folder of the jobs that ask for none.
	normal = "normal"
	// named is a folder that a job asked for by its name.
	named = "named"
	// setAside is a folder that holds something that was set aside, and of
	// which no job was told yet. Its name is the one of the repository, or empty
	// when it belongs to none.
	setAside = "set-aside"
	// toldAside is the same after a job was told.
	toldAside = "told-aside"
)

// label says what a folder is. The empty label stands for a folder without a
// valid label, and for everything that is no folder.
type label struct {
	kind string
	name string
}

// normalLabel is the label of the normal folder.
var normalLabel = label{kind: normal}

// namedLabel is the label of the folder with this name.
func namedLabel(name Name) label {
	return label{kind: named, name: name.given}
}

// readLabel reads the label of the folder at a path.
//
// A label also holds the number of the folder in its file system, and is valid
// only on the folder with this number. So a copy of a folder, which may carry a
// copy of the label, has no valid one.
func readLabel(path string) (label, error) {
	if folder, err := isFolder(path); err != nil || !folder {
		return label{}, err
	}
	content := make([]byte, 64*1024)
	size, err := unix.Lgetxattr(path, labelName, content)
	if errors.Is(err, unix.ENODATA) {
		return label{}, nil
	}
	if err != nil {
		return label{}, &os.PathError{Op: "read the label of", Path: path, Err: err}
	}
	number, err := numberOf(path)
	if err != nil {
		return label{}, err
	}
	parts := strings.SplitN(string(content[:size]), ":", 3)
	if len(parts) != 3 || parts[1] != number {
		return label{}, nil
	}
	return label{kind: parts[0], name: parts[2]}, nil
}

// writeLabel puts a label on the folder at a path.
func writeLabel(path string, l label) error {
	number, err := numberOf(path)
	if err != nil {
		return err
	}
	content := fmt.Sprintf("%s:%s:%s", l.kind, number, l.name)
	if err := unix.Lsetxattr(path, labelName, []byte(content), 0); err != nil {
		return &os.PathError{Op: "put a label on", Path: path, Err: err}
	}
	return nil
}

// numberOf is the number of a folder in its file system.
func numberOf(path string) (string, error) {
	var folder unix.Stat_t
	if err := unix.Lstat(path, &folder); err != nil {
		return "", &os.PathError{Op: "stat", Path: path, Err: err}
	}
	return strconv.FormatUint(folder.Ino, 10), nil
}
