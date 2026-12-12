package main

import (
	"context"
	"log/slog"
	"net/netip"
	"os"

	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/programcommand"
	"company-self-hosted-runners/blocks/go-library/registry"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

type settings struct {
	cacheFolder                    string
	runnerImagesFolder             string
	slotFoldersParentFolder        string
	records                        imagecache.RecordsInStorage
	limits                         limits
	endedRunnerFoldersParentFolder string
	maxWaitingEndedRunners         int
	localNetwork                   []netip.Prefix
}

func main() {
	programcommand.RunTheOneNamedByTheArgument(
		log, "stopped with an error, so the cache stays as it was before the error",
		map[string]programcommand.Command{
			"update":                  programcommand.RunOnce(readUpdateSettings, update),
			"take-from-ended-runners": programcommand.KeepRunning(readTakeFromEndedRunnersSettings, takeFromEndedRunners),
		},
	)
}

func readCacheSettings() (settings, error) {
	required, err := setting.Required(
		"CACHE_FOLDER",
		"RUNNER_IMAGES_FOLDER",
		"LOCAL_NETWORK_ADDRESS_RANGES_FILE",
		"UNUSED_DAYS",
		"MAX_SIZE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		cacheFolder:        required["CACHE_FOLDER"],
		runnerImagesFolder: required["RUNNER_IMAGES_FOLDER"],
	}
	if s.records, err = imagecache.RecordsInStorageFromSettings(); err != nil {
		return settings{}, err
	}
	if s.limits.maxUnused, err = setting.Days("UNUSED_DAYS"); err != nil {
		return settings{}, err
	}
	if s.limits.maxBytes, err = setting.Size("MAX_SIZE"); err != nil {
		return settings{}, err
	}
	if s.localNetwork, err = registry.ReadLocalNetwork(required["LOCAL_NETWORK_ADDRESS_RANGES_FILE"]); err != nil {
		return settings{}, err
	}
	return s, nil
}

func readUpdateSettings(context.Context) (settings, error) {
	s, err := readCacheSettings()
	if err != nil {
		return settings{}, err
	}
	s.slotFoldersParentFolder = setting.Text("SLOT_FOLDERS_PARENT_FOLDER")
	return s, nil
}

func readTakeFromEndedRunnersSettings(context.Context) (settings, error) {
	s, err := readCacheSettings()
	if err != nil {
		return settings{}, err
	}
	required, err := setting.Required("ENDED_RUNNER_FOLDERS_PARENT_FOLDER")
	if err != nil {
		return settings{}, err
	}
	s.endedRunnerFoldersParentFolder = required["ENDED_RUNNER_FOLDERS_PARENT_FOLDER"]
	if s.maxWaitingEndedRunners, err = setting.WholeNumber("MAX_WAITING_ENDED_RUNNERS"); err != nil {
		return settings{}, err
	}
	return s, nil
}
