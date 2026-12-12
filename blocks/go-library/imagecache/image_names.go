package imagecache

import (
	"fmt"

	"company-self-hosted-runners/blocks/go-library/imagelayout"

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

func parseImageNameOfDigest(text, digest string) (reference.Named, error) {
	if !imagelayout.IsDigest(digest) {
		return nil, fmt.Errorf("the image digest %q is not a digest", digest)
	}
	named, err := ParseImageName(text)
	if err != nil {
		return nil, err
	}
	if digested, isDigested := named.(reference.Digested); isDigested && digested.Digest().String() != digest {
		return nil, fmt.Errorf("the image name %q names another digest than %s", text, digest)
	}
	return named, nil
}

func (r Reference) WellFormedName() (reference.Named, error) {
	named, err := parseImageNameOfDigest(r.Name, r.Digest)
	if err != nil {
		return nil, err
	}
	if named.String() != r.Name {
		return nil, fmt.Errorf("the image name %q is not in its normal form %s", r.Name, named)
	}
	return named, nil
}
