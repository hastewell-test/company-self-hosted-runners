package setting

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const longestDays = int(math.MaxInt64 / (24 * time.Hour))

var sizePattern = regexp.MustCompile(`^([0-9]{1,15})([KMGT]?)$`)

func Text(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func Required(names ...string) (map[string]string, error) {
	values := map[string]string{}
	for _, name := range names {
		if values[name] = Text(name); values[name] == "" {
			return nil, fmt.Errorf("the setting %s is missing", name)
		}
	}
	return values, nil
}

func PathInsideStorage(name string) (string, error) {
	path := Text(name)
	if path == "" {
		return "", fmt.Errorf("the setting %s is missing", name)
	}
	if !filepath.IsLocal(path) {
		return "", fmt.Errorf("the setting %s is not a path inside a storage: %q", name, path)
	}
	return path, nil
}

func YesOrNo(name string) (bool, error) {
	switch Text(name) {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	default:
		return false, fmt.Errorf("the setting %s is neither yes nor no: %q", name, Text(name))
	}
}

func WholeNumber(name string) (int, error) {
	number, err := strconv.Atoi(Text(name))
	if err != nil || number < 0 {
		return 0, fmt.Errorf("the setting %s is not a whole number of 0 or more: %q", name, Text(name))
	}
	return number, nil
}

func Days(name string) (time.Duration, error) {
	days, err := strconv.Atoi(Text(name))
	if err != nil || days < 1 || days > longestDays {
		return 0, fmt.Errorf(
			"the setting %s is not a whole number from 1 to %d: %q",
			name, longestDays, Text(name),
		)
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

func Size(name string) (int64, error) {
	match := sizePattern.FindStringSubmatch(strings.ToUpper(Text(name)))
	if match == nil {
		return 0, fmt.Errorf("the setting %s is not a size such as 20G: %q", name, Text(name))
	}
	number, _ := strconv.ParseInt(match[1], 10, 64)
	if match[2] == "" {
		return number, nil
	}
	unit := 10 * (strings.Index("KMGT", match[2]) + 1)
	if number > math.MaxInt64>>unit {
		return 0, fmt.Errorf("the setting %s is too large: %q", name, Text(name))
	}
	return number << unit, nil
}
