// Package configuration defines every setting of the runner system, reads the
// configuration file of the person, and gives each part its values.
//
// The file is read strictly: an unknown or misspelled setting stops the start
// with a clear message. Every value is checked here, where it enters, and
// leaves this package as a typed value that the rest of the program trusts.
package configuration

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Configuration holds every setting of the runner system.
type Configuration struct {
	GitHub   GitHub
	Runners  Runners
	Slots    Slots
	Computer Computer
	Cache    Cache
}

// GitHub says where the runners are registered, and with which app.
type GitHub struct {
	// Exactly one of Organization and Repository is set.
	Organization string
	Repository   Repository
	// RunnerGroup is set only with an organization.
	RunnerGroup string
	App         App
}

// Repository is one repository on GitHub. Its zero value means "none".
type Repository struct {
	Owner string
	Name  string
}

// IsSet says whether a repository is given.
func (r Repository) IsSet() bool { return r.Owner != "" }

// String gives the repository as "owner/name".
func (r Repository) String() string { return r.Owner + "/" + r.Name }

// App is the GitHub App whose key registers the runners.
type App struct {
	ClientID       string
	PrivateKeyFile string // an absolute path
}

// Runners holds what describes the runners.
type Runners struct {
	Owner               string // empty when not set
	Labels              []string
	GitHubDefaultLabels bool
}

// Slots says how many runners of each kind the runner system keeps.
type Slots struct {
	Ephemeral int
	Persisted []PersistedSlot
}

// PersistedSlot is one slot for a persisted runner.
type PersistedSlot struct {
	Name string
}

// Computer holds the behavior on the computer.
type Computer struct {
	StartWithComputer bool
	Limits            Limits
}

// Limits are the two optional limits for the whole runner system.
type Limits struct {
	Processors  float64 // 0 when not set
	MemoryBytes int64   // 0 when not set
}

// Cache holds the settings of the cache.
type Cache struct {
	SizeBytes   int64 // 0 when not set; the cache sets its own default then
	Logins      []Login
	NamedImages NamedImages
}

// Login is the login for one private registry.
type Login struct {
	Registry  string
	Username  string
	TokenFile string // an absolute path
}

// NamedImages are the images that the person names for the cache.
type NamedImages struct {
	Fetched []FetchedImage
	Built   []BuiltImage
}

// FetchedImage is an image that the cache fetches from a registry.
type FetchedImage struct {
	Name string // the name without a version
	// Version is a tag or a digest; empty means that every version is open.
	Version string
}

// BuiltImage is an image that the runner system builds from a recipe.
type BuiltImage struct {
	Name   string
	Recipe string // an absolute path
}

// Read reads and checks the configuration file at path. Relative paths in the
// file are taken from the folder of the file.
func Read(path string) (Configuration, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Configuration{}, fmt.Errorf("reading the configuration file: %w", err)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return Configuration{}, fmt.Errorf("finding the folder of the configuration file: %w", err)
	}
	return parse(data, filepath.Dir(absolute))
}

// parse reads and checks the content of a configuration file in the folder.
func parse(data []byte, folder string) (Configuration, error) {
	var file fileForm
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		if errors.Is(err, io.EOF) {
			return Configuration{}, errors.New("the configuration file is empty")
		}
		return Configuration{}, fmt.Errorf("the configuration file is not valid: %w", inWordsOfThePerson(err))
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Configuration{}, errors.New("the configuration file must hold one document only")
	}
	return file.check(folder)
}

// The two messages of the YAML reader that name the types of this program.
var (
	unknownSetting = regexp.MustCompile(`(?s)field (.+) not found in type \S+`)
	wrongForm      = regexp.MustCompile("(?s)cannot unmarshal !!\\S+(?: `(.*)`)? into (\\S+)")
)

// inWordsOfThePerson puts the messages of the YAML reader into words that do
// not need this program to be understood.
func inWordsOfThePerson(err error) error {
	var typeError *yaml.TypeError
	if !errors.As(err, &typeError) {
		return err
	}
	var messages []string
	for _, message := range typeError.Errors {
		message = unknownSetting.ReplaceAllString(message, `there is no setting "$1" at this place`)
		if parts := wrongForm.FindStringSubmatch(message); parts != nil {
			inWords := "this setting takes " + formOf(parts[2])
			if parts[1] != "" {
				inWords += fmt.Sprintf(", not %q", parts[1])
			}
			message = strings.Replace(message, parts[0], inWords, 1)
		}
		messages = append(messages, message)
	}
	return errors.New(strings.Join(messages, "; "))
}

// formOf names what a setting of the given type takes.
func formOf(goType string) string {
	switch {
	case strings.HasPrefix(goType, "[]"):
		return "a list"
	case goType == "bool":
		return "true or false"
	case goType == "float64" || goType == "int":
		return "a number"
	case goType == "string":
		return "a text"
	}
	return "settings of its own"
}
