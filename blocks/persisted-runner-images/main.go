package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

type settings struct {
	offersFolder        string
	givenImagesListFile string
	offerLoadedFile     string
	pulledImagesRecord  string
	madeImagesRecord    string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := map[string]func(context.Context, settings) error{
		"apply-offer": applyOffer,
	}
	if len(os.Args) != 2 || commands[os.Args[1]] == nil {
		log.Error("stopped, because the command is not apply-offer", "arguments", os.Args[1:])
		os.Exit(1)
	}
	s, err := readSettings()
	if err != nil {
		log.Error("stopped, because a setting is wrong", "error", err)
		os.Exit(1)
	}
	if err := commands[os.Args[1]](ctx, s); err != nil {
		log.Error("stopped with an error", "error", err)
		os.Exit(1)
	}
}

func readSettings() (settings, error) {
	required, err := setting.Required(
		"OFFERS_OF_THE_IMAGE_CACHE_FOLDER",
		"IMAGES_GIVEN_BY_THE_IMAGE_CACHE_LIST_FILE",
		"OFFER_LOADED_FROM_THE_IMAGE_CACHE_FILE",
		"PULLED_IMAGES_RECORD_FILE",
		"MADE_IMAGES_RECORD_FILE",
	)
	if err != nil {
		return settings{}, err
	}
	return settings{
		offersFolder:        required["OFFERS_OF_THE_IMAGE_CACHE_FOLDER"],
		givenImagesListFile: required["IMAGES_GIVEN_BY_THE_IMAGE_CACHE_LIST_FILE"],
		offerLoadedFile:     required["OFFER_LOADED_FROM_THE_IMAGE_CACHE_FILE"],
		pulledImagesRecord:  required["PULLED_IMAGES_RECORD_FILE"],
		madeImagesRecord:    required["MADE_IMAGES_RECORD_FILE"],
	}, nil
}
