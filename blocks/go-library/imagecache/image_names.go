package imagecache

import (
	_ "crypto/sha256"
	"fmt"
	"regexp"

	"github.com/distribution/reference"
)

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func IsDigest(text string) bool {
	return digestPattern.MatchString(text)
}

func ParseImageName(text string) (reference.Named, error) {
	named, err := reference.ParseNormalizedNamed(text)
	if err != nil {
		return nil, err
	}
	_, isTagged := named.(reference.Tagged)
	_, isDigested := named.(reference.Digested)
	if !isTagged && !isDigested {
		return nil, fmt.Errorf("the image name %q has neither a tag nor a digest", text)
	}
	return reference.ParseDockerRef(text)
}

func TagOf(name string) string {
	named, err := reference.ParseNormalizedNamed(name)
	if err != nil {
		return ""
	}
	if tagged, ok := named.(reference.Tagged); ok {
		return tagged.Tag()
	}
	return ""
}
