package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"company-self-hosted-runners/blocks/go-library/setting"
)

type storageTemplate struct {
	folder         string
	outcomeIsKnown chan struct{}
}

type templateMaker struct {
	project string
	service string
}

func readStorageTemplateSettings() (storageTemplate, *templateMaker, error) {
	template := storageTemplate{folder: setting.Text("RUNNER_STORAGE_TEMPLATE"), outcomeIsKnown: make(chan struct{})}
	maker := templateMaker{
		project: setting.Text("RUNNER_STORAGE_TEMPLATE_MAKER_PROJECT"),
		service: setting.Text("RUNNER_STORAGE_TEMPLATE_MAKER_SERVICE"),
	}
	switch {
	case maker.project == "" && maker.service == "":
		close(template.outcomeIsKnown)
		return template, nil, nil
	case maker.project == "" || maker.service == "" || template.folder == "":
		return template, nil, errors.New(
			"the settings RUNNER_STORAGE_TEMPLATE_MAKER_PROJECT and RUNNER_STORAGE_TEMPLATE_MAKER_SERVICE " +
				"go together, and only with RUNNER_STORAGE_TEMPLATE",
		)
	default:
		return template, &maker, nil
	}
}

func (t storageTemplate) learnOutcomeOf(ctx context.Context, maker templateMaker) {
	log.Info(
		"makes new runner storages once the storage template of this start is made",
		"project", maker.project, "service", maker.service,
	)
	err := maker.waitForItsEnd(ctx)
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		log.Info("the storage template of this start is made, so new runner storages are made from it")
	} else {
		log.Error(
			"the storage template of this start was not made, so new runner storages are made from the storage "+
				"template as it is, or empty if there is none",
			"error", err,
		)
	}
	close(t.outcomeIsKnown)
}

func (m templateMaker) waitForItsEnd(ctx context.Context) error {
	output, err := exec.CommandContext(
		ctx, "docker", "compose", "--project-name", m.project, "wait", m.service,
	).CombinedOutput()
	if err == nil {
		return nil
	}
	if strings.Contains(string(output), "exited with status code") {
		return fmt.Errorf("%s ended without success: %s", m.service, strings.TrimSpace(string(output)))
	}
	return fmt.Errorf("could not learn how %s ended: %w: %s", m.service, err, strings.TrimSpace(string(output)))
}

func (t storageTemplate) outcomeKnown() bool {
	select {
	case <-t.outcomeIsKnown:
		return true
	default:
		return false
	}
}

func (t storageTemplate) waitForOutcome(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-t.outcomeIsKnown:
		return true
	}
}
