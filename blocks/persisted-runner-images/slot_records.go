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

func readSlotRecords(ctx context.Context, s settings) (imagecache.Records, error) {
	pulled, err := readEndOfRecordAsRootless(ctx, s.pulledImagesRecord)
	if err != nil {
		return imagecache.Records{}, err
	}
	made, err := readEndOfRecordAsRootless(ctx, s.madeImagesRecord)
	if err != nil {
		return imagecache.Records{}, err
	}
	readAt := time.Now().UTC()
	var records imagecache.Records
	var badLines [2]int
	records.Pulled, badLines[0] = imagecache.ParsePulledImages(pulled, readAt)
	records.Made, badLines[1] = imagecache.ParseMadeImages(made, readAt)
	for index, record := range []string{s.pulledImagesRecord, s.madeImagesRecord} {
		if badLines[index] > 0 {
			log.Warn("skipped lines that are not well-formed records", "record", record, "lines", badLines[index])
		}
	}
	return records, nil
}

func readEndOfRecordAsRootless(ctx context.Context, record string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, longestRecordRead)
	defer cancel()
	read, err := asRootless(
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
