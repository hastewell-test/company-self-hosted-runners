package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const runnerProgramUser = "runner"

type runnerProgram struct {
	folder        string
	originalFiles map[string]bool
	runnerUser    syscall.Credential
}

type owner struct {
	uid, gid int
}

func newRunnerProgram(folder, originalFilesList string) (runnerProgram, error) {
	program := runnerProgram{folder: folder}
	originalFiles, err := rememberOriginalFiles(folder, originalFilesList)
	if err != nil {
		return program, err
	}
	program.originalFiles = map[string]bool{}
	for _, name := range originalFiles {
		program.originalFiles[name] = true
	}
	program.runnerUser, err = credentialOf(runnerProgramUser)
	return program, err
}

func rememberOriginalFiles(folder, originalFilesList string) ([]string, error) {
	if _, err := os.Stat(originalFilesList); errors.Is(err, os.ErrNotExist) {
		names, err := entryNames(folder)
		if err != nil {
			return nil, fmt.Errorf("could not list the files of the runner program: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(originalFilesList), 0o755); err != nil {
			return nil, fmt.Errorf("could not make the folder of the list of the runner program's files: %w", err)
		}
		if err := os.WriteFile(originalFilesList+".new", []byte(strings.Join(names, "\n")+"\n"), 0o644); err != nil {
			return nil, fmt.Errorf("could not write the list of the runner program's files: %w", err)
		}
		if err := os.Rename(originalFilesList+".new", originalFilesList); err != nil {
			return nil, fmt.Errorf("could not write the list of the runner program's files: %w", err)
		}
	}
	data, err := os.ReadFile(originalFilesList)
	if err != nil {
		return nil, fmt.Errorf("could not read the list of the runner program's files: %w", err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n"), nil
}

func credentialOf(userName string) (syscall.Credential, error) {
	found, err := user.Lookup(userName)
	if err != nil {
		return syscall.Credential{}, fmt.Errorf("could not find the user %s: %w", userName, err)
	}
	groupIDs, err := found.GroupIds()
	if err != nil {
		return syscall.Credential{}, fmt.Errorf("could not find the groups of the user %s: %w", userName, err)
	}
	credential := syscall.Credential{}
	if credential.Uid, err = idNumber(found.Uid); err != nil {
		return credential, err
	}
	if credential.Gid, err = idNumber(found.Gid); err != nil {
		return credential, err
	}
	for _, groupID := range groupIDs {
		group, err := idNumber(groupID)
		if err != nil {
			return credential, err
		}
		credential.Groups = append(credential.Groups, group)
	}
	return credential, nil
}

func idNumber(id string) (uint32, error) {
	number, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("could not read the user or group id %q: %w", id, err)
	}
	return uint32(number), nil
}

func (p runnerProgram) reset() error {
	names, err := entryNames(p.folder)
	if err != nil {
		return fmt.Errorf("could not list the files of the runner program: %w", err)
	}
	for _, name := range names {
		if !p.originalFiles[name] {
			if err := os.RemoveAll(filepath.Join(p.folder, name)); err != nil {
				return fmt.Errorf("could not reset the runner program: %w", err)
			}
		}
	}
	return nil
}

func (p runnerProgram) configure(name, registrationToken string, wanted registrationSettings) error {
	configure := exec.Command(
		filepath.Join(p.folder, "config.sh"), "--unattended",
		"--url", wanted.URL,
		"--token", registrationToken,
		"--name", name,
		"--labels", wanted.Labels,
		"--runnergroup", wanted.RunnerGroup,
		"--work", "_work",
		"--replace",
	)
	configure.Dir = p.folder
	configure.Env = p.environment()
	configure.Stdout, configure.Stderr = os.Stdout, os.Stderr
	configure.SysProcAttr = &syscall.SysProcAttr{Credential: &p.runnerUser}
	if err := configure.Run(); err != nil {
		return fmt.Errorf("the runner program could not register the runner: %w", err)
	}
	return nil
}

func (p runnerProgram) environment() []string {
	var environment []string
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "APP_PRIVATE_KEY=") && !strings.HasPrefix(variable, "HOME=") {
			environment = append(environment, variable)
		}
	}
	return append(environment, "HOME="+p.folder)
}

func (p runnerProgram) registeredRunnerID() (string, error) {
	data, err := os.ReadFile(filepath.Join(p.folder, ".runner"))
	if err != nil {
		return "", fmt.Errorf("could not read the runner program's registration: %w", err)
	}
	var registration struct {
		AgentID json.Number `json:"agentId"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")), &registration); err != nil ||
		!runnerIDPattern.MatchString(registration.AgentID.String()) {
		return "", fmt.Errorf("the runner program's registration holds no runner id")
	}
	return registration.AgentID.String(), nil
}

func (p runnerProgram) handOverRegistration(runnerFolder *os.Root, to owner) error {
	names, err := entryNames(p.folder)
	if err != nil {
		return fmt.Errorf("could not list the files of the runner program: %w", err)
	}
	for _, name := range names {
		if name != ".runner" && !p.originalFiles[name] && isFile(filepath.Join(p.folder, name)) {
			if err := p.copyInto(runnerFolder, name, to); err != nil {
				return err
			}
		}
	}
	return p.copyInto(runnerFolder, ".runner", to)
}

func (p runnerProgram) copyInto(runnerFolder *os.Root, name string, to owner) error {
	data, err := os.ReadFile(filepath.Join(p.folder, name))
	if err != nil {
		return fmt.Errorf("could not read the registration file %s: %w", name, err)
	}
	unfinished := name + unfinishedSuffix
	if err := runnerFolder.Remove(unfinished); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not hand over the registration file %s: %w", name, err)
	}
	file, err := runnerFolder.OpenFile(unfinished, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("could not hand over the registration file %s: %w", name, err)
	}
	err = file.Chown(to.uid, to.gid)
	if err == nil {
		_, err = file.Write(data)
	}
	if closeError := file.Close(); err == nil {
		err = closeError
	}
	if err == nil {
		err = runnerFolder.Rename(unfinished, name)
	}
	if err != nil {
		return fmt.Errorf("could not hand over the registration file %s: %w", name, err)
	}
	return nil
}

func openRunnerFolder(folder string, seen os.FileInfo) (*os.Root, owner, error) {
	runnerFolder, err := os.OpenRoot(folder)
	if err != nil {
		return nil, owner{}, fmt.Errorf("could not open the folder of the runner: %w", err)
	}
	opened, err := runnerFolder.Stat(".")
	if err != nil || !os.SameFile(opened, seen) {
		runnerFolder.Close()
		return nil, owner{}, fmt.Errorf("the folder of the runner changed while the registrar opened it")
	}
	stat := opened.Sys().(*syscall.Stat_t)
	return runnerFolder, owner{uid: int(stat.Uid), gid: int(stat.Gid)}, nil
}

func entryNames(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name()
	}
	return names, nil
}
