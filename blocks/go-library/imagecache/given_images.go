package imagecache

import (
	"fmt"
	"slices"
	"time"

	"github.com/distribution/reference"
)

func GivenImagesFile(docker string) string {
	return docker + "-docker"
}

func GivenImageLine(givenAt time.Time, digest, name string) string {
	return fmt.Sprintf("%d %s %s\n", givenAt.Unix(), digest, name)
}

type GivenImage struct {
	Time   time.Time
	Digest string
	Name   reference.Named
}

func ParseGivenImages(data []byte, readAt time.Time) (given []GivenImage, badLines int) {
	for _, fields := range wholeLines(data, 3, &badLines) {
		at, digest, ok := timeAndDigest(fields, readAt)
		name, err := ParseImageName(fields[2])
		if !ok || err != nil || !namesDigest(name, digest) {
			badLines++
			continue
		}
		given = append(given, GivenImage{Time: at, Digest: digest, Name: name})
	}
	return given, badLines
}

func (g GivenImage) Line() string {
	return GivenImageLine(g.Time, g.Digest, g.Name.String())
}

func (g GivenImage) StillBelongsToTheCache(records Records) bool {
	return !records.namedAfter(g.Name.String(), g.Time)
}

func (r Records) namedAfter(name string, after time.Time) bool {
	for _, image := range r.namedImages() {
		if image.Name != nil && image.Name.String() == name && image.Time.After(after) {
			return true
		}
	}
	return false
}

func (r Records) latestPullOf(name string) (RecordedImage, bool) {
	var latest RecordedImage
	found := false
	for _, pull := range r.Pulled {
		if pull.Name.String() == name && (!found || !pull.Time.Before(latest.Time)) {
			latest, found = pull, true
		}
	}
	return latest, found
}

func ReplaceableDigests(offered OfferedImage, given []GivenImage, records Records) []string {
	var replaceable []string
	add := func(digest string) {
		if digest != offered.Digest && !slices.Contains(replaceable, digest) {
			replaceable = append(replaceable, digest)
		}
	}
	for _, image := range given {
		if image.Name.String() == offered.Name && image.StillBelongsToTheCache(records) {
			add(image.Digest)
		}
	}
	if pull, found := records.latestPullOf(offered.Name); found && pull.Time.Before(offered.PulledAt) &&
		!records.namedAfter(offered.Name, pull.Time) {
		add(pull.Digest)
	}
	return replaceable
}
