// Package runner makes the machine of one runner, lets the runner take a job,
// and ends the machine.
//
// A runner has a machine of its own, the one of company-isolation-blocks. In
// the Docker of that machine runs one container of the basic environment, with
// full rights that count only inside the machine and with a Docker of its own.
// The runner application runs directly in this container, and so does a job.
//
// An ephemeral runner gets a new machine for every job. The data of the
// machine of a persisted runner lies in a folder. A machine starts only once,
// so after a stop a new one starts on the same folder and finds the same
// container.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// container is the name of the container of the runner in the Docker of
	// its machine.
	container = "runner"
	// socket is where the Docker of a machine listens, inside the machine.
	socket = "unix:///run/user/1000/docker.sock"
	// programs is where a machine and the container in it have the programs of
	// the folder Parts.Programs.
	programs = "/opt/runner-system"
	// numbers is how many user numbers a machine gets. They are enough for
	// one more machine in a container of the runner, which needs the numbers
	// up to 165536, and for the one in the container of that machine.
	numbers = "465536"
)

// Cache is the address under which the runners get the images of a registry.
type Cache struct {
	// Registry is the name of the registry, such as docker.io.
	Registry string
	// Address is where the cache answers, such as http://10.1.0.4:5000.
	Address string
}

// Parts are what every runner is made of. The folders lie on the computer of
// the Docker that starts the machines.
type Parts struct {
	// Isolation is the folder with the files of company-isolation-blocks.
	Isolation string
	// Programs is the folder with the programs of inside-a-runner and the
	// command work-folder. Everyone may read and run them.
	Programs string
	// Image is the basic environment in the Docker that starts the machines.
	Image string
	// ControlGroup is set when the Docker that starts the machines is the one
	// of a machine itself. It is the control group that this outer machine
	// names in /run/machine-cgroup-parent.
	ControlGroup string
	// Caches and Openings are passed to every machine. An opening has the form
	// of the option --open of the machine.
	Caches   []Cache
	Openings []string
	// Output gets what the runner application says.
	Output io.Writer
}

// Machine is the running machine of one runner.
type Machine struct {
	parts Parts
	name  string
}

// Start starts the machine with the given name. A machine that an earlier run
// left under this name is ended first. With a data folder, the runner is a
// persisted one: it finds there everything that it had before. Without one,
// everything ends with the machine.
func (p Parts) Start(ctx context.Context, name, data string) (*Machine, error) {
	m := &Machine{parts: p, name: name}
	if err := m.End(ctx); err != nil {
		return nil, err
	}
	if err := m.start(ctx, data); err != nil {
		return nil, errors.Join(err, m.End(context.WithoutCancel(ctx)))
	}
	return m, nil
}

// start starts the machine and the container of the runner in it.
func (m *Machine) start(ctx context.Context, data string) error {
	if err := m.startMachine(ctx, data); err != nil {
		return err
	}
	there, err := m.output(ctx, "ps", "--all", "--quiet", "--filter", "name=^"+container+"$")
	if err != nil {
		return err
	}
	if there == "" {
		if err := m.bringImage(ctx); err != nil {
			return err
		}
		if err := m.makeContainer(ctx); err != nil {
			return err
		}
	}
	if _, err := m.output(ctx, "start", container); err != nil {
		return err
	}
	return m.waitForDocker(ctx)
}

// startMachine starts the machine itself.
func (m *Machine) startMachine(ctx context.Context, data string) error {
	arguments := []string{"start", m.name, "--range", numbers, "--hand", m.parts.Programs + ":" + programs + ":ro"}
	if data != "" {
		if err := os.MkdirAll(data, 0o755); err != nil {
			return err
		}
		arguments = append(arguments, "--data", data)
	}
	if m.parts.ControlGroup != "" {
		arguments = append(arguments, "--cgroup", m.parts.ControlGroup+"/"+m.name)
	}
	for _, c := range m.parts.Caches {
		arguments = append(arguments, "--cache", c.Registry+"="+c.Address)
	}
	for _, o := range m.parts.Openings {
		arguments = append(arguments, "--open", o)
	}
	_, err := m.parts.machineProgram(ctx, arguments...)
	return err
}

// bringImage copies the basic environment into the Docker of the machine.
func (m *Machine) bringImage(ctx context.Context) error {
	save := exec.CommandContext(ctx, "docker", "save", m.parts.Image)
	var saveSays bytes.Buffer
	save.Stderr = &saveSays
	image, err := save.StdoutPipe()
	if err != nil {
		return err
	}
	load := m.docker(ctx, "load")
	var loadSays bytes.Buffer
	load.Stdin, load.Stderr = image, &loadSays
	if err := save.Start(); err != nil {
		return err
	}
	loadError := load.Start()
	// Only the second command reads the image now. So the first one ends when
	// the second one does, and does not wait for a reader forever.
	image.Close()
	if loadError == nil {
		loadError = load.Wait()
	}
	err = errors.Join(explain(save.Wait(), &saveSays), explain(loadError, &loadSays))
	if err != nil {
		return fmt.Errorf("copying the image %s into the machine: %w", m.parts.Image, err)
	}
	return nil
}

// makeContainer makes the container of the runner. What a later version of the
// runner system changes comes in at every start of the machine, through the
// mounted folders, because this container of a persisted runner stays.
func (m *Machine) makeContainer(ctx context.Context) error {
	_, err := m.output(ctx, "create", "--name", container, "--hostname", container,
		// An init program clears away the ended processes that a job leaves.
		"--init", "--privileged", "--cgroupns=host", "--user", "0:0",
		"--mount", "type=volume,src=work,dst=/home/runner/_work",
		"--mount", "type=volume,src=docker,dst=/var/lib/docker",
		"--tmpfs", "/run/machine:exec",
		"--volume", programs+":"+programs+":ro",
		// The Docker of the machine, as the README of company-isolation-blocks
		// hands it to a container, and the addresses of its caches.
		"--volume", "/usr/local/bin:/opt/machine/bin:ro",
		"--volume", "/lib:/opt/machine/lib:ro",
		"--volume", "/usr/lib:/opt/machine/usr/lib:ro",
		"--volume", "/usr/sbin:/opt/machine/usr/sbin:ro",
		"--volume", "/opt/company-isolation/docker-for-a-container:/opt/machine/shim:ro",
		"--volume", "/run/machine-cgroup-parent:/run/machine-cgroup-parent:ro",
		"--volume", "/home/rootless/.config/docker/certs.d:/etc/docker/certs.d:ro",
		"--entrypoint", programs+"/keep-docker-running.sh",
		m.parts.Image)
	return err
}

// waitForDocker waits until the Docker of the runner answers.
func (m *Machine) waitForDocker(ctx context.Context) error {
	_, err := m.output(ctx, "exec", container, "timeout", "60", "sh", "-c",
		"until docker info >/dev/null 2>&1; do sleep 0.2; done")
	if err != nil {
		return fmt.Errorf("the Docker of the runner %q does not answer: %w", m.name, err)
	}
	return nil
}

// TakeOneJob starts the runner application with a registration for one job and
// returns when that job has ended. It fails when no job began.
func (m *Machine) TakeOneJob(ctx context.Context, registration string) error {
	command := m.docker(ctx, "exec", "--interactive", "--user", "runner", container, programs+"/take-one-job.sh")
	command.Stdin = strings.NewReader(registration)
	command.Stdout, command.Stderr = m.parts.Output, m.parts.Output
	err := command.Run()
	var ended *exec.ExitError
	if errors.As(err, &ended) && ended.ExitCode() == 1 {
		return fmt.Errorf("the runner %q ended without a job", m.name)
	}
	if err != nil {
		return fmt.Errorf("the connection to the runner %q is lost: %w", m.name, err)
	}
	return nil
}

// WaitUntilFree waits until the runner can take a job. A runner application
// that lost its connection to TakeOneJob goes on with its job, and the Docker
// of a runner may be starting again. It fails when the machine is gone.
func (m *Machine) WaitUntilFree(ctx context.Context) error {
	if _, err := m.output(ctx, "exec", "--user", "runner", container, programs+"/wait-until-free.sh"); err != nil {
		return err
	}
	return m.waitForDocker(ctx)
}

// PutFoldersBack puts the normal working folder of every repository back. When
// it fails, the runner must not take a job, because the job could work in a
// folder that it did not ask for.
func (m *Machine) PutFoldersBack(ctx context.Context) error {
	if _, err := m.output(ctx, "exec", "--user", "0:0", container, programs+"/put-folders-back.sh"); err != nil {
		return fmt.Errorf("putting the working folders of the runner %q back: %w", m.name, err)
	}
	return nil
}

// End ends the machine at once, with everything that runs in it. The data
// folder of a persisted runner stays.
func (m *Machine) End(ctx context.Context) error {
	there, err := outputOf(exec.CommandContext(ctx, "docker", "ps", "--all", "--quiet", "--filter", "name=^"+regexp.QuoteMeta(m.name)+"$"))
	if err != nil || there == "" {
		return err
	}
	_, err = m.parts.machineProgram(ctx, "end", m.name)
	return err
}

// EndAll ends every machine that the Docker knows.
func (p Parts) EndAll(ctx context.Context) error {
	machines, err := p.machineProgram(ctx, "list")
	if err != nil || machines == "" {
		return err
	}
	for line := range strings.Lines(machines) {
		if _, err := p.machineProgram(ctx, "end", strings.Fields(line)[0]); err != nil {
			return err
		}
	}
	return nil
}

// removed is the end of the name of a data folder that is being removed.
const removed = ".removed"

// RemoveData removes the data folder of a persisted runner whose machine has
// ended. The folder gets another name first. So no runner starts on a part of it
// when the removal is broken off, and FinishRemovals removes the rest.
func (p Parts) RemoveData(ctx context.Context, data string) error {
	data = filepath.Clean(data)
	if !filepath.IsAbs(data) || data == "/" {
		return fmt.Errorf("the data folder %q is not an absolute path of a folder", data)
	}
	if err := p.removeFolder(ctx, data+removed); err != nil {
		return err
	}
	if err := os.Rename(data, data+removed); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return p.removeFolder(ctx, data+removed)
}

// FinishRemovals removes what RemoveData left in the folder that holds the data
// of the persisted runners, when it was broken off.
func (p Parts) FinishRemovals(ctx context.Context, folder string) error {
	left, err := filepath.Glob(filepath.Join(folder, "*"+removed))
	if err != nil {
		return err
	}
	for _, data := range left {
		if err := p.removeFolder(ctx, data); err != nil {
			return err
		}
	}
	return nil
}

// removeFolder removes a folder with everything in it. Its files belong to many
// user numbers, so a container removes it.
func (p Parts) removeFolder(ctx context.Context, data string) error {
	if _, err := os.Lstat(data); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_, err := outputOf(exec.CommandContext(ctx, "docker", "run", "--rm", "--user", "0:0",
		"--volume", filepath.Dir(data)+":/parent", "--entrypoint", "rm", p.Image,
		"-rf", "--", "/parent/"+filepath.Base(data)))
	return err
}

// docker is a docker command for the Docker of the machine.
func (m *Machine) docker(ctx context.Context, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker",
		append([]string{"exec", "--interactive", "--env", "DOCKER_HOST=" + socket, m.name, "docker"}, arguments...)...)
}

// output runs a docker command in the machine and returns what it prints.
func (m *Machine) output(ctx context.Context, arguments ...string) (string, error) {
	return outputOf(m.docker(ctx, arguments...))
}

// machineProgram runs the program of company-isolation-blocks that starts and
// ends machines.
func (p Parts) machineProgram(ctx context.Context, arguments ...string) (string, error) {
	return outputOf(exec.CommandContext(ctx, filepath.Join(p.Isolation, "machine", "machine.sh"), arguments...))
}

// outputOf runs a command and returns its output. An error carries what the
// command said about it.
func outputOf(command *exec.Cmd) (string, error) {
	var says bytes.Buffer
	command.Stderr = &says
	output, err := command.Output()
	if err != nil {
		err = fmt.Errorf("%s: %w", filepath.Base(command.Path), explain(err, &says))
	}
	return strings.TrimSpace(string(output)), err
}

// explain adds to the error of a command what the command said about it.
func explain(err error, says *bytes.Buffer) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(says.String()))
}
