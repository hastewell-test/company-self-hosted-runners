package slotstorage

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

func Name(slot int) string {
	return strconv.Itoa(slot)
}

func SlotOf(storageName string) (slot int, isSlot bool) {
	slot, err := strconv.Atoi(storageName)
	return slot, err == nil && slot > 0 && Name(slot) == storageName
}

func Folders(parentFolder string) ([]string, error) {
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
	folders := make([]string, 0, len(slots))
	for _, slot := range slots {
		folders = append(folders, filepath.Join(parentFolder, Name(slot)))
	}
	return folders, nil
}
