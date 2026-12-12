package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"company-self-hosted-runners/blocks/go-library/imagecache"
)

const (
	jobDockerProjectName             = "job-docker-of-slot-preparation"
	exitCodeWhenJobDockerDataIsInUse = 75
)

var (
	errJobDockerDataIsInUse = errors.New("another sandbox holds the job Docker's data")
	errLeftoverJobDocker    = errors.New("a job Docker left by an earlier slot preparation stays")
)

type jobDockerSession struct {
	settings settings
	unusable error
	running  bool
	started  *slotDocker
}

func openJobDockerSession(ctx context.Context, s settings) *jobDockerSession {
	session := &jobDockerSession{settings: s}
	if err := session.removeLeftover(ctx); err != nil {
		log.Error("could not remove the job Docker left by an earlier slot preparation, "+
			"so the job Docker gets no offer before a later start", "error", err)
		session.unusable = errLeftoverJobDocker
	}
	return session
}

func (j *jobDockerSession) docker(ctx context.Context) (slotDocker, error) {
	if j.started != nil {
		return *j.started, nil
	}
	if j.unusable != nil {
		return slotDocker{}, j.unusable
	}
	docker, err := j.start(ctx)
	if err != nil {
		j.unusable = err
		return slotDocker{}, err
	}
	j.started = &docker
	return docker, nil
}

func (j *jobDockerSession) close(ctx context.Context) {
	if !j.running {
		return
	}
	if err := j.stop(ctx); err != nil {
		log.Error("could not stop the job Docker of the slot's preparation, so the next start removes it", "error", err)
	}
}

func (j *jobDockerSession) removeLeftover(ctx context.Context) error {
	list, err := asRootless(ctx, "docker", "ps", "--all", "--quiet",
		"--filter", "label=com.docker.compose.project="+jobDockerProjectName)
	if err != nil {
		return err
	}
	containers, err := list.Output()
	if err != nil {
		return fmt.Errorf("could not look for a job Docker left by an earlier slot preparation: %w", err)
	}
	if strings.TrimSpace(string(containers)) == "" {
		return nil
	}
	return j.stop(ctx)
}

func (j *jobDockerSession) start(ctx context.Context) (slotDocker, error) {
	start, err := asRootless(ctx, "sh", filepath.Join(j.settings.sandboxBlockFolder, "start-sandbox.sh"),
		jobDockerProjectName)
	if err != nil {
		return slotDocker{}, err
	}
	start.Env = append(start.Env, "DOCKER_DATA_VOLUME="+j.settings.jobDockerDataVolume)
	var startLog strings.Builder
	start.Stderr = &startLog
	containerID, err := start.Output()
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) &&
		exitErr.ExitCode() == exitCodeWhenJobDockerDataIsInUse {
		return slotDocker{}, errJobDockerDataIsInUse
	}
	if err != nil {
		os.Stderr.WriteString(startLog.String())
		return slotDocker{}, fmt.Errorf("could not start the job Docker: %w", err)
	}
	j.running = true
	docker := slotDocker{name: imagecache.JobDocker, run: inSandbox(strings.TrimSpace(string(containerID)))}
	dataFolder, err := dockerDataFolderOf(ctx, docker)
	if err != nil {
		return slotDocker{}, err
	}
	docker.pulledRecord = filepath.Join(dataFolder, j.settings.jobDockerPulledImagesRecordInDataVolume)
	docker.madeRecord = filepath.Join(dataFolder, j.settings.jobDockerMadeImagesRecordInDataVolume)
	return docker, nil
}

func inSandbox(containerID string) func(context.Context, string, ...string) (*exec.Cmd, error) {
	return func(ctx context.Context, name string, arguments ...string) (*exec.Cmd, error) {
		inSandbox := append([]string{"exec", "--interactive", "--user", rootlessUser, containerID, name}, arguments...)
		return asRootless(ctx, "docker", inSandbox...)
	}
}

func dockerDataFolderOf(ctx context.Context, job slotDocker) (string, error) {
	read, err := job.run(ctx, "printenv", "DOCKER_DATA_VOLUME_FOLDER")
	if err != nil {
		return "", err
	}
	answer, err := read.Output()
	if err != nil {
		return "", fmt.Errorf("could not read where the job Docker keeps its data: %w", err)
	}
	folder := strings.TrimSpace(string(answer))
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("the job Docker names no folder for its data: %q", folder)
	}
	return folder, nil
}

func (j *jobDockerSession) stop(ctx context.Context) error {
	stop, err := asRootless(ctx, "sh", filepath.Join(j.settings.sandboxBlockFolder, "stop-sandbox.sh"),
		jobDockerProjectName)
	if err != nil {
		return err
	}
	stop.Stderr = os.Stderr
	if err := stop.Run(); err != nil {
		return fmt.Errorf("could not stop the job Docker: %w", err)
	}
	return nil
}
