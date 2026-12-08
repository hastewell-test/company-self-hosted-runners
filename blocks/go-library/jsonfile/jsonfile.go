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
	if err := writeDurably(file+".new", data); err != nil {
		return fmt.Errorf("could not write %s: %w", file, err)
	}
	return os.Rename(file+".new", file)
}

func writeDurably(file string, data []byte) error {
	written, err := os.Create(file)
	if err != nil {
		return err
	}
	if _, err := written.Write(data); err != nil {
		written.Close()
		return err
	}
	if err := written.Sync(); err != nil {
		written.Close()
		return err
	}
	return written.Close()
}
