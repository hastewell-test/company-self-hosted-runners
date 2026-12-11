package imagecache

import (
	"fmt"

	"github.com/distribution/reference"
)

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
