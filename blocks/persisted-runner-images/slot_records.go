package main

import (
	"context"
	"strconv"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"
)

const (
	longestRecordRead               = 60 * time.Second
	endOfRecordUnlessNotAFileScript = `[ ! -f "$1" ] || exec tail -c "$2" "$1"`
)

func (d slotDocker) readRecords(ctx context.Context) (imagecache.Records, error) {
	pulled, err := d.readEndOfRecord(ctx, d.pulledRecord)
	if err != nil {
		return imagecache.Records{}, err
	}
	made, err := d.readEndOfRecord(ctx, d.madeRecord)
	if err != nil {
		return imagecache.Records{}, err
	}
	readAt := time.Now().UTC()
	var records imagecache.Records
	var badLines [2]int
	records.Pulled, badLines[0] = imagecache.ParsePulledImages(pulled, readAt)
	records.Made, badLines[1] = imagecache.ParseMadeImages(made, readAt)
	for index, record := range []string{d.pulledRecord, d.madeRecord} {
		if badLines[index] > 0 {
			log.Warn("skipped lines that are not well-formed records", "docker", d.name, "record", record,
				"lines", badLines[index])
		}
	}
	return records, nil
}

func (d slotDocker) readEndOfRecord(ctx context.Context, record string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, longestRecordRead)
	defer cancel()
	read, err := d.run(
		ctx, "sh", "-c", endOfRecordUnlessNotAFileScript, "sh", record, strconv.Itoa(imagecache.EndOfRecordBytes),
	)
	if err != nil {
		return nil, err
	}
	lastBytes, err := read.Output()
	if err != nil {
		return nil, err
	}
	return imagecache.EndOfRecord(lastBytes), nil
}
