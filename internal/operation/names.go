package operation

import (
	"encoding/base32"
	"regexp"
	"strings"
)

// The names of the folder and the machine of a persisted runner begin with one of
// these. The second one says that the rest is encoded.
const (
	plainStart   = "persisted-"
	encodedStart = "persisted_"
)

// plain is a name that can stand in the name of a machine as it is.
var plain = regexp.MustCompile(`^[a-z0-9-]+$`)

// encoding writes any name with the characters that Docker takes.
var encoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// folderOf gives the name of the data folder of a persisted runner, which is also
// the name of its machine. GitHub and the configuration treat names without case,
// so two spellings of one name are one runner.
func folderOf(name string) string {
	name = strings.ToLower(name)
	if plain.MatchString(name) {
		return plainStart + name
	}
	return encodedStart + encoding.EncodeToString([]byte(name))
}

// nameOf gives the name of the persisted runner that a data folder belongs to.
func nameOf(folder string) (string, bool) {
	if name, found := strings.CutPrefix(folder, plainStart); found {
		return name, plain.MatchString(name)
	}
	if encoded, found := strings.CutPrefix(folder, encodedStart); found {
		name, err := encoding.DecodeString(encoded)
		return string(name), err == nil
	}
	return "", false
}
