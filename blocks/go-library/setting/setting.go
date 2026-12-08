package setting

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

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
