package configuration

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/distribution/reference"
)

// defaultRunnerGroup is the runner group when an organization names none.
const defaultRunnerGroup = "Default"

// The labels that the runner system makes itself start with these words. They
// stand here because a free label may not start with one of them.
const (
	OwnerLabel     = "owner:"
	KindLabel      = "kind:"
	ProcessorLabel = "processor:"
	RunnerLabel    = "runner:"
)

// madeLabels holds all of them.
var madeLabels = []string{OwnerLabel, KindLabel, ProcessorLabel, RunnerLabel}

// RandomLength is the number of random characters at the end of the name of a
// runner on GitHub.
const RandomLength = 26

// maxSlotNameLength is the longest name of a persisted slot, in characters. A
// runner name on GitHub has at most 64, and a hyphen and the random characters
// come after the name of the slot.
const maxSlotNameLength = 64 - 1 - RandomLength

// notInRunnerNames are the characters that GitHub takes in no runner name.
const notInRunnerNames = `"/:<>\|*?`

// maxLabelLength is the longest label that GitHub takes, in characters.
const maxLabelLength = 256

// The underscore stands in the logins of users that an enterprise manages.
var (
	loginPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	repositoryPattern = regexp.MustCompile(`^([A-Za-z0-9_-]+)/([A-Za-z0-9._-]+)$`)
)

// check checks the whole file. Relative paths are taken from the folder.
func (f fileForm) check(folder string) (Configuration, error) {
	var c Configuration
	var err error
	if c.GitHub, err = f.GitHub.check(folder); err != nil {
		return Configuration{}, err
	}
	if c.Runners, err = f.Runners.check(); err != nil {
		return Configuration{}, err
	}
	if c.Slots, err = f.Slots.check(); err != nil {
		return Configuration{}, err
	}
	if c.Computer, err = f.Computer.check(); err != nil {
		return Configuration{}, err
	}
	if c.Cache, err = f.Cache.check(folder); err != nil {
		return Configuration{}, err
	}
	return c, nil
}

// check checks the place of the runners and the app.
func (g *gitHubForm) check(folder string) (GitHub, error) {
	if g == nil {
		return GitHub{}, errors.New("the setting \"github\" is missing")
	}
	var out GitHub
	switch {
	case g.Organization != nil && g.Repository != nil:
		return GitHub{}, errors.New("\"github\" takes either \"organization\" or \"repository\", not both")
	case g.Organization != nil:
		if err := checkLogin(*g.Organization); err != nil {
			return GitHub{}, fmt.Errorf("\"github.organization\": %w", err)
		}
		out.Organization = *g.Organization
		out.RunnerGroup = defaultRunnerGroup
		if g.RunnerGroup != nil {
			if strings.TrimSpace(*g.RunnerGroup) == "" {
				return GitHub{}, errors.New("\"github.runner-group\" is empty")
			}
			out.RunnerGroup = *g.RunnerGroup
		}
	case g.Repository != nil:
		repository, err := parseRepository(*g.Repository)
		if err != nil {
			return GitHub{}, fmt.Errorf("\"github.repository\": %w", err)
		}
		out.Repository = repository
		if g.RunnerGroup != nil {
			return GitHub{}, errors.New("\"github.runner-group\" exists only with \"github.organization\"")
		}
	default:
		return GitHub{}, errors.New("\"github\" needs \"organization\" or \"repository\"")
	}
	if g.App == nil {
		return GitHub{}, errors.New("the setting \"github.app\" is missing")
	}
	if g.App.ClientID == nil || strings.TrimSpace(*g.App.ClientID) == "" {
		return GitHub{}, errors.New("the setting \"github.app.client-id\" is missing")
	}
	out.App.ClientID = *g.App.ClientID
	keyFile, err := requiredPath(g.App.PrivateKeyFile, "github.app.private-key-file", folder)
	if err != nil {
		return GitHub{}, err
	}
	out.App.PrivateKeyFile = keyFile
	return out, nil
}

// check checks what describes the runners.
func (r runnersForm) check() (Runners, error) {
	var out Runners
	if r.Owner != nil {
		if err := checkLogin(*r.Owner); err != nil {
			return Runners{}, fmt.Errorf("\"runners.owner\": %w", err)
		}
		out.Owner = *r.Owner
	}
	for _, label := range r.Labels {
		if err := checkFreeLabel(label); err != nil {
			return Runners{}, fmt.Errorf("\"runners.labels\": %w", err)
		}
	}
	out.Labels = r.Labels
	if r.GitHubDefaultLabels != nil {
		out.GitHubDefaultLabels = *r.GitHubDefaultLabels
	}
	return out, nil
}

// check checks the number of slots and the names of the persisted runners.
func (s *slotsForm) check() (Slots, error) {
	if s == nil {
		return Slots{}, errors.New("the setting \"slots\" is missing")
	}
	if s.Ephemeral == nil {
		return Slots{}, errors.New("the setting \"slots.ephemeral\" is missing")
	}
	if *s.Ephemeral < 0 {
		return Slots{}, errors.New("\"slots.ephemeral\" cannot be negative")
	}
	out := Slots{Ephemeral: int(*s.Ephemeral)}
	seen := map[string]bool{}
	for i, slot := range s.Persisted {
		if slot.Name == nil || strings.TrimSpace(*slot.Name) == "" {
			return Slots{}, fmt.Errorf("\"slots.persisted\", entry %d: the setting \"name\" is missing", i+1)
		}
		name := *slot.Name
		if err := checkSlotName(name); err != nil {
			return Slots{}, fmt.Errorf("\"slots.persisted\", name %q: %w", name, err)
		}
		key := strings.ToLower(name) // GitHub treats labels without case
		if seen[key] {
			return Slots{}, fmt.Errorf("\"slots.persisted\": the name %q is given twice; each persisted runner needs its own name", name)
		}
		seen[key] = true
		out.Persisted = append(out.Persisted, PersistedSlot{Name: name})
	}
	if out.Ephemeral == 0 && len(out.Persisted) == 0 {
		return Slots{}, errors.New("\"slots\" needs at least one slot")
	}
	return out, nil
}

// check checks the behavior on the computer.
func (c computerForm) check() (Computer, error) {
	var out Computer
	if c.StartWithComputer != nil {
		out.StartWithComputer = *c.StartWithComputer
	}
	if c.Limits.Processors != nil {
		if processors := *c.Limits.Processors; !(processors > 0) || math.IsInf(processors, 1) {
			return Computer{}, errors.New("\"computer.limits.processors\" must be a number above 0")
		}
		out.Limits.Processors = *c.Limits.Processors
	}
	if c.Limits.Memory != nil {
		size, err := parseSize(*c.Limits.Memory)
		if err != nil {
			return Computer{}, fmt.Errorf("\"computer.limits.memory\": %w", err)
		}
		out.Limits.MemoryBytes = size
	}
	return out, nil
}

// check checks the size of the cache, its logins and its named images.
func (c cacheForm) check(folder string) (Cache, error) {
	var out Cache
	if c.Size != nil {
		size, err := parseSize(*c.Size)
		if err != nil {
			return Cache{}, fmt.Errorf("\"cache.size\": %w", err)
		}
		out.SizeBytes = size
	}
	registries := map[string]bool{}
	for i, form := range c.Logins {
		login, err := form.check(folder)
		if err != nil {
			return Cache{}, fmt.Errorf("\"cache.logins\", entry %d: %w", i+1, err)
		}
		key := strings.ToLower(login.Registry) // host names have no case
		if registries[key] {
			return Cache{}, fmt.Errorf("\"cache.logins\": the registry %q has more than one login", login.Registry)
		}
		registries[key] = true
		out.Logins = append(out.Logins, login)
	}
	for i, image := range c.NamedImages.Fetched {
		fetched, err := image.check()
		if err != nil {
			return Cache{}, fmt.Errorf("\"cache.named-images.fetched\", entry %d: %w", i+1, err)
		}
		out.NamedImages.Fetched = append(out.NamedImages.Fetched, fetched)
	}
	for i, image := range c.NamedImages.Built {
		built, err := image.check(folder)
		if err != nil {
			return Cache{}, fmt.Errorf("\"cache.named-images.built\", entry %d: %w", i+1, err)
		}
		out.NamedImages.Built = append(out.NamedImages.Built, built)
	}
	return out, nil
}

// check checks the login for one registry.
func (l loginForm) check(folder string) (Login, error) {
	if l.Registry == nil || strings.TrimSpace(*l.Registry) == "" {
		return Login{}, errors.New("the setting \"registry\" is missing")
	}
	if strings.ContainsAny(*l.Registry, "/ ") {
		return Login{}, fmt.Errorf("%q is not a registry host", *l.Registry)
	}
	if l.Username == nil || strings.TrimSpace(*l.Username) == "" {
		return Login{}, errors.New("the setting \"username\" is missing")
	}
	tokenFile, err := requiredPath(l.TokenFile, "token-file", folder)
	if err != nil {
		return Login{}, err
	}
	return Login{Registry: *l.Registry, Username: *l.Username, TokenFile: tokenFile}, nil
}

// check checks the name of a fetched image and takes its version apart.
func (f fetchedImageForm) check() (FetchedImage, error) {
	if f.Name == nil || strings.TrimSpace(*f.Name) == "" {
		return FetchedImage{}, errors.New("the setting \"name\" is missing")
	}
	named, err := reference.ParseNormalizedNamed(*f.Name)
	if err != nil {
		return FetchedImage{}, fmt.Errorf("%q is not an image name: %w", *f.Name, err)
	}
	out := FetchedImage{Name: named.Name()}
	tagged, hasTag := named.(reference.Tagged)
	digested, hasDigest := named.(reference.Digested)
	switch {
	case hasTag && hasDigest:
		return FetchedImage{}, fmt.Errorf("%q names a tag and a digest; give one version only", *f.Name)
	case hasTag:
		out.Version = tagged.Tag()
	case hasDigest:
		out.Version = digested.Digest().String()
	}
	return out, nil
}

// check checks the name and the recipe of a built image.
func (b builtImageForm) check(folder string) (BuiltImage, error) {
	if b.Name == nil || strings.TrimSpace(*b.Name) == "" {
		return BuiltImage{}, errors.New("the setting \"name\" is missing")
	}
	name := *b.Name
	named, err := reference.ParseNormalizedNamed(name)
	if err != nil {
		return BuiltImage{}, fmt.Errorf("%q is not an image name: %w", name, err)
	}
	// Without a registry host, a name means a public image of Docker Hub, and
	// a job could get that image when the cache is empty.
	if !startsWithHost(name, named) {
		return BuiltImage{}, fmt.Errorf("%q must start with a registry host, such as \"registry.example.com/\" or \"docker.io/\"", name)
	}
	if !reference.IsNameOnly(named) {
		return BuiltImage{}, fmt.Errorf("%q is named with a version; a built image is named without one", name)
	}
	recipe, err := requiredPath(b.Recipe, "recipe", folder)
	if err != nil {
		return BuiltImage{}, err
	}
	return BuiltImage{Name: named.Name(), Recipe: recipe}, nil
}

// startsWithHost says whether the person wrote the registry host in the name.
// Docker Hub has two host names, and the parsed name holds only "docker.io".
func startsWithHost(name string, parsed reference.Named) bool {
	return strings.HasPrefix(name, reference.Domain(parsed)+"/") || strings.HasPrefix(name, "index.docker.io/")
}

// checkLogin checks the form of a GitHub login of a user or an organization.
func checkLogin(login string) error {
	if !loginPattern.MatchString(login) {
		return fmt.Errorf("%q is not a GitHub login", login)
	}
	return nil
}

// parseRepository reads a repository that is written as "owner/name".
func parseRepository(text string) (Repository, error) {
	parts := repositoryPattern.FindStringSubmatch(text)
	if parts == nil {
		return Repository{}, fmt.Errorf("%q must be written as \"owner/name\"", text)
	}
	return Repository{Owner: parts[1], Name: parts[2]}, nil
}

// checkFreeLabel checks a label that the person gives to the runners.
func checkFreeLabel(label string) error {
	if err := checkLabelText(label); err != nil {
		return err
	}
	lower := strings.ToLower(label)
	for _, start := range madeLabels {
		if strings.HasPrefix(lower, start) {
			return fmt.Errorf("the label %q starts with %q, which the runner system uses for the labels it makes", label, start)
		}
	}
	return nil
}

// checkSlotName checks the name of a persisted slot. It becomes the start of the
// names of its runners on GitHub, and a label that only they carry.
func checkSlotName(name string) error {
	switch {
	case strings.TrimSpace(name) != name:
		return fmt.Errorf("the name %q starts or ends with a space", name)
	case strings.ContainsAny(name, notInRunnerNames):
		return fmt.Errorf("the name %q holds one of the characters %s, which GitHub takes in no runner name", name, notInRunnerNames)
	case utf8.RuneCountInString(name) > maxSlotNameLength:
		return fmt.Errorf("the name %q is longer than %d characters", name, maxSlotNameLength)
	}
	return checkLabelText(RunnerLabel + name)
}

// checkLabelText checks what GitHub takes as a label.
func checkLabelText(label string) error {
	switch {
	case strings.TrimSpace(label) == "":
		return errors.New("a label is empty")
	case strings.TrimSpace(label) != label:
		return fmt.Errorf("the label %q starts or ends with a space", label)
	case strings.Contains(label, ","):
		return fmt.Errorf("the label %q holds a comma", label)
	case utf8.RuneCountInString(label) > maxLabelLength:
		return fmt.Errorf("the label %q is longer than %d characters", label, maxLabelLength)
	}
	return nil
}

// requiredPath checks that a path is given and makes it absolute.
func requiredPath(value *string, setting, folder string) (string, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return "", fmt.Errorf("the setting %q is missing", setting)
	}
	if filepath.IsAbs(*value) {
		return filepath.Clean(*value), nil
	}
	return filepath.Join(folder, *value), nil
}
