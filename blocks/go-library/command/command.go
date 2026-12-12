package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/taskactivity"
)

const waitForOutputAfterStop = 10 * time.Second

func RunQuietly(ctx context.Context, progressed func(), name string, arguments ...string) error {
	command := exec.CommandContext(ctx, name, arguments...)
	command.Stderr = os.Stderr
	if progressed == nil {
		return command.Run()
	}
	if err := command.Start(); err != nil {
		return err
	}
	stopWatching := taskactivity.Watch(taskactivity.OfProcess(command.Process.Pid), progressed)
	defer stopWatching()
	return command.Wait()
}

func New(ctx context.Context, name string, arguments ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, name, arguments...)
	command.WaitDelay = waitForOutputAfterStop
	return command
}

func AsUser(ctx context.Context, userName, name string, arguments ...string) (*exec.Cmd, error) {
	account, err := user.Lookup(userName)
	if err != nil {
		return nil, fmt.Errorf("could not find the user %s: %w", userName, err)
	}
	credential, err := credentialOf(account)
	if err != nil {
		return nil, fmt.Errorf("could not read the ids of the user %s: %w", userName, err)
	}
	command := New(ctx, name, arguments...)
	command.SysProcAttr = &syscall.SysProcAttr{Credential: credential}
	command.Env = environmentOf(account)
	return command, nil
}

func credentialOf(account *user.User) (*syscall.Credential, error) {
	userID, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	groupID, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	groupIDs, err := account.GroupIds()
	if err != nil {
		return nil, err
	}
	credential := &syscall.Credential{Uid: uint32(userID), Gid: uint32(groupID)}
	for _, text := range groupIDs {
		id, err := strconv.ParseUint(text, 10, 32)
		if err != nil {
			return nil, err
		}
		credential.Groups = append(credential.Groups, uint32(id))
	}
	return credential, nil
}

func environmentOf(account *user.User) []string {
	ofTheUser := []string{"HOME=" + account.HomeDir, "USER=" + account.Username, "LOGNAME=" + account.Username}
	var environment []string
	for _, variable := range os.Environ() {
		if !slices.ContainsFunc(ofTheUser, func(userVariable string) bool { return sameName(variable, userVariable) }) {
			environment = append(environment, variable)
		}
	}
	return append(environment, ofTheUser...)
}

func sameName(variable, other string) bool {
	name, _, _ := strings.Cut(variable, "=")
	otherName, _, _ := strings.Cut(other, "=")
	return name == otherName
}
