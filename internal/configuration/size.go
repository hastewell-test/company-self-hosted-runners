package configuration

import (
	"fmt"
	"strconv"
	"strings"
)

// sizeUnits are the units that a size takes, from the longest suffix down.
var sizeUnits = []struct {
	suffix string
	bytes  int64
}{
	{"TiB", 1 << 40},
	{"GiB", 1 << 30},
	{"MiB", 1 << 20},
	{"KiB", 1 << 10},
	{"B", 1},
}

// parseSize reads a size such as "8GiB" or "512MiB".
func parseSize(text string) (int64, error) {
	for _, unit := range sizeUnits {
		number, found := strings.CutSuffix(text, unit.suffix)
		if !found {
			continue
		}
		value, err := strconv.ParseInt(number, 10, 64)
		if err != nil || value <= 0 {
			break
		}
		if value > (1<<63-1)/unit.bytes {
			return 0, fmt.Errorf("%q is too large", text)
		}
		return value * unit.bytes, nil
	}
	return 0, fmt.Errorf("%q is not a size; write a whole number and one of TiB, GiB, MiB, KiB or B, such as \"8GiB\"", text)
}
