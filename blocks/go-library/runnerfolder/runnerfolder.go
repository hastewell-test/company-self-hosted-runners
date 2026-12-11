package runnerfolder

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

const (
	StorageFolderName                    = "storage"
	ImagesGivenByTheImageCacheFolderName = "images-given-by-the-image-cache"
)

func Storage(runnerFolder string) string {
	return filepath.Join(runnerFolder, StorageFolderName)
}

func ImagesGivenByTheImageCache(runnerFolder string) string {
	return filepath.Join(runnerFolder, ImagesGivenByTheImageCacheFolderName)
}

func MakeFoldersInside(runnerFolder string) error {
	if err := os.MkdirAll(Storage(runnerFolder), 0o755); err != nil {
		return fmt.Errorf("could not make the storage in the runner folder %s: %w", runnerFolder, err)
	}
	given := ImagesGivenByTheImageCache(runnerFolder)
	if err := os.MkdirAll(given, 0o755); err != nil {
		return fmt.Errorf("could not make the folder of given images in the runner folder %s: %w", runnerFolder, err)
	}
	return os.Chmod(given, 0o755)
}

func SlotName(slot int) string {
	return strconv.Itoa(slot)
}

func SlotOf(folderName string) (slot int, isSlot bool) {
	slot, err := strconv.Atoi(folderName)
	return slot, err == nil && slot > 0 && SlotName(slot) == folderName
}

func Slots(parentFolder string) ([]string, error) {
	entries, err := os.ReadDir(parentFolder)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var slots []int
	for _, entry := range entries {
		if slot, isSlot := SlotOf(entry.Name()); isSlot && entry.IsDir() {
			slots = append(slots, slot)
		}
	}
	slices.Sort(slots)
	names := make([]string, 0, len(slots))
	for _, slot := range slots {
		names = append(names, SlotName(slot))
	}
	return names, nil
}
