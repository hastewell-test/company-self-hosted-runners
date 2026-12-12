package imagecache

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagelayout"

	"github.com/distribution/reference"
)

const (
	LargestRecord    = 4 << 20
	EndOfRecordBytes = LargestRecord + 1
	longestLine      = 64 << 10
)

type RecordedImage struct {
	Time   time.Time
	Digest string
	Name   reference.Named
	Layers []string
}

type ContainerCreation struct {
	Time   time.Time
	Digest string
}

type Records struct {
	Pulled    []RecordedImage
	Made      []RecordedImage
	Creations []ContainerCreation
}

func ReadEndOfRecord(file *os.File) ([]byte, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > EndOfRecordBytes {
		if _, err := file.Seek(info.Size()-EndOfRecordBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, EndOfRecordBytes))
	if err != nil {
		return nil, err
	}
	return EndOfRecord(data), nil
}

func EndOfRecord(lastBytes []byte) []byte {
	if len(lastBytes) <= LargestRecord {
		return lastBytes
	}
	_, wholeLines, _ := bytes.Cut(lastBytes[len(lastBytes)-EndOfRecordBytes:], []byte("\n"))
	return wholeLines
}

func ParsePulledImages(data []byte, readAt time.Time) (pulled []RecordedImage, badLines int) {
	for _, fields := range wholeLines(data, 4, &badLines) {
		at, digest, ok := timeAndDigest(fields, readAt)
		name, err := ParseImageName(fields[2])
		layers, layersOK := parseLayers(fields[3])
		if !ok || err != nil || !layersOK || !namesDigest(name, digest) {
			badLines++
			continue
		}
		pulled = append(pulled, RecordedImage{Time: at, Digest: digest, Name: name, Layers: layers})
	}
	return pulled, badLines
}

func ParseMadeImages(data []byte, readAt time.Time) (made []RecordedImage, badLines int) {
	for _, fields := range wholeLines(data, 4, &badLines) {
		at, digest, ok := timeAndDigest(fields, readAt)
		name, nameOK := parseOptionalImageName(fields[2], digest)
		layers, layersOK := parseLayers(fields[3])
		if !ok || !nameOK || !layersOK {
			badLines++
			continue
		}
		made = append(made, RecordedImage{Time: at, Digest: digest, Name: name, Layers: layers})
	}
	return made, badLines
}

func ParseContainerCreations(data []byte, readAt time.Time) (creations []ContainerCreation, badLines int) {
	for _, fields := range wholeLines(data, 2, &badLines) {
		at, digest, ok := timeAndDigest(fields, readAt)
		if !ok {
			badLines++
			continue
		}
		creations = append(creations, ContainerCreation{Time: at, Digest: digest})
	}
	return creations, badLines
}

func wholeLines(data []byte, fieldCount int, badLines *int) [][]string {
	var lines [][]string
	for len(data) > 0 {
		line, rest, complete := bytes.Cut(data, []byte("\n"))
		if !complete {
			break
		}
		data = rest
		fields := strings.Split(string(line), " ")
		if len(line) > longestLine || len(fields) != fieldCount {
			*badLines++
			continue
		}
		lines = append(lines, fields)
	}
	return lines
}

func timeAndDigest(fields []string, readAt time.Time) (time.Time, string, bool) {
	if len(fields[0]) == 0 || len(fields[0]) > 12 || strings.TrimLeft(fields[0], "0123456789") != "" {
		return time.Time{}, "", false
	}
	seconds, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || !imagelayout.IsDigest(fields[1]) {
		return time.Time{}, "", false
	}
	at := time.Unix(seconds, 0).UTC()
	if at.After(readAt) {
		at = readAt
	}
	return at, fields[1], true
}

func parseOptionalImageName(field, digest string) (reference.Named, bool) {
	if field == "-" {
		return nil, true
	}
	name, err := ParseImageName(field)
	return name, err == nil && namesDigest(name, digest)
}

func parseLayers(field string) ([]string, bool) {
	if field == "-" {
		return nil, true
	}
	layers := strings.Split(field, ",")
	if len(layers) > imagelayout.MostLayersOfAnImage {
		return nil, false
	}
	for _, layer := range layers {
		if !imagelayout.IsDigest(layer) {
			return nil, false
		}
	}
	return layers, true
}

func namesDigest(name reference.Named, digest string) bool {
	digested, ok := name.(reference.Digested)
	return !ok || digested.Digest().String() == digest
}
