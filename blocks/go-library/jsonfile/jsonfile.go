package jsonfile

import (
	"encoding/json"
	"fmt"
	"os"
)

func Write(file string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(file+".new", data, 0o644); err != nil {
		return fmt.Errorf("could not write %s: %w", file, err)
	}
	return os.Rename(file+".new", file)
}
