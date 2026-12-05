package imagecache

import (
	"regexp"
	"strings"
)

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func IsDigest(text string) bool {
	return digestPattern.MatchString(text)
}

func SplitImageName(name string) (registry, repository, tag string, ok bool) {
	registry, path, found := strings.Cut(name, "/")
	if !found || !strings.ContainsAny(registry, ".:") && registry != "localhost" {
		return "", "", "", false
	}
	path, _, _ = strings.Cut(path, "@")
	if colon := strings.LastIndex(path, ":"); colon > strings.LastIndex(path, "/") {
		path, tag = path[:colon], path[colon+1:]
	}
	return registry, path, tag, path != ""
}
