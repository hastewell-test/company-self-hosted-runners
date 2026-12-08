package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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
	var noted runnersStartedAnew
	data, err := os.ReadFile(r.file)
	if os.IsNotExist(err) {
		return noted, false, nil
	}
	if err != nil {
		return noted, false, fmt.Errorf("could not read the record of when the runners started anew: %w", err)
	}
	if err := json.Unmarshal(data, &noted); err != nil || noted.At.IsZero() {
		return noted, false, fmt.Errorf("the record of when the runners started anew is not readable: %s", r.file)
	}
	return noted, true, nil
}

func (r runnersStartedAnewRecord) write(noted runnersStartedAnew) error {
	return jsonfile.Write(r.file, noted)
}

func noteWhenRunnersStartedAnew(ctx context.Context, r *runners, record runnersStartedAnewRecord) (time.Time, error) {
	adopting, err := r.anyAlive(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if adopting {
		noted, found, err := record.read()
		if err != nil {
			log.Warn("notes the runners as started anew now, because the earlier record is not usable", "error", err)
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
