package imagecache

import (
	"fmt"
	"os"
	"path/filepath"

	"company-self-hosted-runners/blocks/go-library/beneath"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
	"company-self-hosted-runners/blocks/go-library/setting"

	"golang.org/x/sys/unix"
)

const (
	ContainerCreationsRecord = "container-creations"
	PulledImagesRecord       = "pulled-images"
	MadeImagesRecord         = "made-images"
)

var RecordKinds = []string{ContainerCreationsRecord, PulledImagesRecord, MadeImagesRecord}

type RecordInStorage struct {
	Docker string
	Kind   string
	Path   string
}

type RecordsInStorage []RecordInStorage

func RecordsInStorageFromSettings() (RecordsInStorage, error) {
	var records RecordsInStorage
	for _, record := range []struct{ docker, kind, setting string }{
		{RunnerDocker, ContainerCreationsRecord, "RUNNER_DOCKER_CONTAINER_CREATIONS_IN_STORAGE"},
		{RunnerDocker, PulledImagesRecord, "RUNNER_DOCKER_PULLED_IMAGES_IN_STORAGE"},
		{RunnerDocker, MadeImagesRecord, "RUNNER_DOCKER_MADE_IMAGES_IN_STORAGE"},
		{JobDocker, ContainerCreationsRecord, "JOB_DOCKER_CONTAINER_CREATIONS_IN_STORAGE"},
		{JobDocker, PulledImagesRecord, "JOB_DOCKER_PULLED_IMAGES_IN_STORAGE"},
		{JobDocker, MadeImagesRecord, "JOB_DOCKER_MADE_IMAGES_IN_STORAGE"},
	} {
		path, err := setting.PathInsideStorage(record.setting)
		if err != nil {
			return nil, err
		}
		records = append(records, RecordInStorage{Docker: record.docker, Kind: record.kind, Path: path})
	}
	return records, nil
}

func ReadRecordInRunnerFolder(runnerFolder, inStorage string) ([]byte, error) {
	record, err := openBeneath(runnerFolder, filepath.Join(runnerfolder.StorageFolderName, inStorage))
	if err != nil {
		return nil, err
	}
	defer record.Close()
	return ReadEndOfRecord(record)
}

func openBeneath(root, relative string) (*os.File, error) {
	file, err := beneath.Open(root, relative, unix.O_RDONLY|unix.O_NONBLOCK)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("%s is not a regular file", filepath.Join(root, relative))
	}
	return file, nil
}
