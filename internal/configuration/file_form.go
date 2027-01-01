package configuration

// fileForm is the configuration file as the person writes it. A pointer is
// nil when the setting is not in the file. A list that is not in the file is
// empty.
type fileForm struct {
	GitHub   *gitHubForm  `yaml:"github"`
	Runners  runnersForm  `yaml:"runners"`
	Slots    *slotsForm   `yaml:"slots"`
	Computer computerForm `yaml:"computer"`
	Cache    cacheForm    `yaml:"cache"`
}

type gitHubForm struct {
	Organization *string  `yaml:"organization"`
	Repository   *string  `yaml:"repository"`
	RunnerGroup  *string  `yaml:"runner-group"`
	App          *appForm `yaml:"app"`
}

type appForm struct {
	ClientID       *string `yaml:"client-id"`
	PrivateKeyFile *string `yaml:"private-key-file"`
}

type runnersForm struct {
	Owner               *string  `yaml:"owner"`
	Labels              []string `yaml:"labels"`
	GitHubDefaultLabels *bool    `yaml:"github-default-labels"`
}

type slotsForm struct {
	Ephemeral *int                `yaml:"ephemeral"`
	Persisted []persistedSlotForm `yaml:"persisted"`
}

type persistedSlotForm struct {
	Name *string `yaml:"name"`
}

type computerForm struct {
	StartWithComputer *bool      `yaml:"start-with-computer"`
	Limits            limitsForm `yaml:"limits"`
}

type limitsForm struct {
	Processors *float64 `yaml:"processors"`
	Memory     *string  `yaml:"memory"`
}

type cacheForm struct {
	Size        *string         `yaml:"size"`
	Logins      []loginForm     `yaml:"logins"`
	NamedImages namedImagesForm `yaml:"named-images"`
}

type loginForm struct {
	Registry  *string `yaml:"registry"`
	Username  *string `yaml:"username"`
	TokenFile *string `yaml:"token-file"`
}

type namedImagesForm struct {
	Fetched []fetchedImageForm `yaml:"fetched"`
	Built   []builtImageForm   `yaml:"built"`
}

type fetchedImageForm struct {
	Name *string `yaml:"name"`
}

type builtImageForm struct {
	Name   *string `yaml:"name"`
	Recipe *string `yaml:"recipe"`
}
