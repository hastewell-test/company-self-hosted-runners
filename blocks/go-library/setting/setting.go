package setting

import (
	"fmt"
	"os"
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
