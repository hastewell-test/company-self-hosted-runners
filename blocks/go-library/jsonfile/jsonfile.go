package jsonfile

import (
	"encoding/json"

	"company-self-hosted-runners/blocks/go-library/durablefile"
)

func Write(file string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return durablefile.Write(file, data)
}
