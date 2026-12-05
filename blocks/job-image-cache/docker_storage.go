package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"

	bolt "go.etcd.io/bbolt"
)

const (
	contentFolderInDockerData    = "containerd/daemon/io.containerd.content.v1.content/blobs/sha256"
	metadataFileInDockerData     = "containerd/daemon/io.containerd.metadata.v1.bolt/meta.db"
	containersFolderInDockerData = "containers"
	containerdNamespace          = "moby"
	largestContainerCreations    = 1 << 20
	largestContainerConfig       = 1 << 20
)

var recordLine = regexp.MustCompile(`^([0-9]{1,12}) (sha256:[0-9a-f]{64})$`)

type storedImage struct {
	name      string
	digest    string
	createdAt time.Time
	updatedAt time.Time
	labels    map[string]string
}

func (i storedImage) namedAt() time.Time {
	namedAt := i.createdAt
	if i.updatedAt.After(namedAt) {
		namedAt = i.updatedAt
	}
	if now := time.Now(); namedAt.After(now) {
		return now
	}
	return namedAt
}

type dockerStorage struct {
	root   string
	layout dockerLayout
	images []storedImage
}

func readDockerStorage(root string, layout dockerLayout) (storage dockerStorage, err error) {
	storage = dockerStorage{root: root, layout: layout}
	metadata, err := openBeneath(root, filepath.Join(layout.data, metadataFileInDockerData), false)
	if errors.Is(err, os.ErrNotExist) {
		return storage, nil
	}
	if err != nil {
		return storage, fmt.Errorf("could not open the image list of %s: %w", root, err)
	}
	defer metadata.Close()
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if problem := recover(); problem != nil {
			storage.images = nil
			err = fmt.Errorf("could not read the image list of %s: %v", root, problem)
		}
	}()
	db, err := bolt.Open(
		fmt.Sprintf("/proc/self/fd/%d", metadata.Fd()), 0o444, &bolt.Options{ReadOnly: true, Timeout: 10 * time.Second},
	)
	if err != nil {
		return storage, fmt.Errorf("could not open the image list of %s: %w", root, err)
	}
	defer db.Close()
	err = db.View(func(tx *bolt.Tx) error {
		storage.images = imagesIn(tx)
		return nil
	})
	return storage, err
}

func imagesIn(tx *bolt.Tx) []storedImage {
	imagesBucket := bucket(tx, "v1", containerdNamespace, "images")
	if imagesBucket == nil {
		return nil
	}
	var images []storedImage
	imagesBucket.ForEach(func(name, _ []byte) error {
		if image, ok := storedImageIn(tx, imagesBucket.Bucket(name), string(name)); ok {
			images = append(images, image)
		}
		return nil
	})
	return images
}

func storedImageIn(tx *bolt.Tx, imageBucket *bolt.Bucket, name string) (storedImage, bool) {
	if imageBucket == nil {
		return storedImage{}, false
	}
	target := imageBucket.Bucket([]byte("target"))
	if target == nil {
		return storedImage{}, false
	}
	image := storedImage{name: name, digest: string(target.Get([]byte("digest"))), labels: map[string]string{}}
	if !imagecache.IsDigest(image.digest) {
		return storedImage{}, false
	}
	if createdAt := imageBucket.Get([]byte("createdat")); createdAt != nil {
		image.createdAt.UnmarshalBinary(createdAt)
	}
	if updatedAt := imageBucket.Get([]byte("updatedat")); updatedAt != nil {
		image.updatedAt.UnmarshalBinary(updatedAt)
	}
	if blob := bucket(tx, "v1", containerdNamespace, "content", "blob", image.digest, "labels"); blob != nil {
		blob.ForEach(func(key, value []byte) error {
			image.labels[string(key)] = string(value)
			return nil
		})
	}
	return image, true
}

func bucket(tx *bolt.Tx, names ...string) *bolt.Bucket {
	current := tx.Bucket([]byte(names[0]))
	for _, name := range names[1:] {
		if current == nil {
			return nil
		}
		current = current.Bucket([]byte(name))
	}
	return current
}

func (s dockerStorage) has(name, digest string) bool {
	for _, image := range s.images {
		if image.name == name && image.digest == digest {
			return true
		}
	}
	return false
}

func (s dockerStorage) openBlob(digest string) (*os.File, error) {
	if !imagecache.IsDigest(digest) {
		return nil, fmt.Errorf("%q is not a digest", digest)
	}
	return openBeneath(
		s.root, filepath.Join(s.layout.data, contentFolderInDockerData, strings.TrimPrefix(digest, "sha256:")), false,
	)
}

func (s dockerStorage) readBlob(digest string) ([]byte, error) {
	blob, err := s.openBlob(digest)
	if err != nil {
		return nil, err
	}
	defer blob.Close()
	return readAtMost(blob, largestManifest)
}

func (s dockerStorage) blobMatches(digest string) bool {
	blob, err := s.openBlob(digest)
	if err != nil {
		return false
	}
	defer blob.Close()
	return readerMatchesDigest(blob, digest)
}

func (s dockerStorage) lastContainerCreations() map[string]time.Time {
	lastCreations := map[string]time.Time{}
	now := time.Now()
	note := func(digest string, createdAt time.Time) {
		if imagecache.IsDigest(digest) && !createdAt.After(now) && createdAt.After(lastCreations[digest]) {
			lastCreations[digest] = createdAt
		}
	}
	containersFolder := filepath.Join(s.layout.data, containersFolderInDockerData)
	if folder, err := openBeneath(s.root, containersFolder, true); err == nil {
		names, _ := folder.Readdirnames(-1)
		folder.Close()
		for _, name := range names {
			data, err := s.readFile(filepath.Join(containersFolder, name, "config.v2.json"), largestContainerConfig)
			if err != nil {
				continue
			}
			var container struct {
				Image   string
				Created time.Time
			}
			if json.Unmarshal(data, &container) == nil {
				note(container.Image, container.Created)
			}
		}
	}
	data, err := s.readEndOfFile(s.layout.containerCreations, largestContainerCreations)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn(
				"could not read the record of container creations, so it is not counted",
				"file", s.layout.containerCreations, "error", err,
			)
		}
		return lastCreations
	}
	for _, line := range strings.Split(string(data), "\n") {
		if digest, createdAt, ok := parseRecordLine(line); ok {
			note(digest, createdAt)
		}
	}
	return lastCreations
}

func (s dockerStorage) pulledImages() map[string]bool {
	pulled := map[string]bool{}
	record, err := openBeneath(s.root, s.layout.imagePulls, false)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn(
				"could not read the record of image pulls, so no image counts as pulled",
				"file", s.layout.imagePulls, "error", err,
			)
		}
		return pulled
	}
	defer record.Close()
	present := map[string]bool{}
	for _, image := range s.images {
		present[image.digest] = true
	}
	lines := bufio.NewScanner(record)
	for lines.Scan() {
		if digest, _, ok := parseRecordLine(lines.Text()); ok && present[digest] {
			pulled[digest] = true
		}
	}
	if err := lines.Err(); err != nil {
		log.Warn(
			"could not read the whole record of image pulls, so images in the rest of it do not count as pulled",
			"file", s.layout.imagePulls, "error", err,
		)
	}
	return pulled
}

func parseRecordLine(line string) (digest string, at time.Time, ok bool) {
	match := recordLine.FindStringSubmatch(line)
	if match == nil {
		return "", time.Time{}, false
	}
	seconds, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return "", time.Time{}, false
	}
	return match[2], time.Unix(seconds, 0), true
}

func (s dockerStorage) readEndOfFile(relative string, limit int64) ([]byte, error) {
	file, err := openBeneath(s.root, relative, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() <= limit {
		return readAtMost(file, limit)
	}
	if _, err := file.Seek(info.Size()-limit, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, err
	}
	_, wholeLines, _ := bytes.Cut(data, []byte("\n"))
	return wholeLines, nil
}

func (s dockerStorage) readFile(relative string, limit int64) ([]byte, error) {
	file, err := openBeneath(s.root, relative, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readAtMost(file, limit)
}
