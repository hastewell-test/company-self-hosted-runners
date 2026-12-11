package main

import (
	"fmt"
	"time"

	"company-self-hosted-runners/blocks/go-library/jsonfile"
)

type runnersStartedAnew struct {
	At time.Time
}

type runnersStartedAnewRecord struct {
	file string
}

func (r runnersStartedAnewRecord) read() (runnersStartedAnew, bool, error) {
	return readRecordFile(r.file, "record of when the runners started anew", func(noted runnersStartedAnew) bool {
		return !noted.At.IsZero()
	})
}

func (r runnersStartedAnewRecord) write(noted runnersStartedAnew) error {
	return jsonfile.Write(r.file, noted)
}

func noteWhenRunnersStartedAnew(record runnersStartedAnewRecord, adopting bool) (time.Time, error) {
	if adopting {
		noted, found, err := record.read()
		if err != nil {
			return time.Time{}, err
		}
		if found {
			return noted.At, nil
		}
	}
	noted := runnersStartedAnew{At: time.Now()}
	if err := record.write(noted); err != nil {
		return time.Time{}, fmt.Errorf("could not note when the runners started anew: %w", err)
	}
	return noted.At, nil
}
