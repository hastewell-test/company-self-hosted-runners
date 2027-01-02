// Package place is the one place on the computer where the whole runner system
// lives: a machine of company-isolation-blocks, which is the outer wall, and one
// Docker volume, which holds what is kept between two starts.
//
// Everything else of the runner system is inside the outer machine, also the
// machines of the runners and their images. So it ends with the outer machine, and
// two runner systems on one computer share nothing.
package place

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"company-self-hosted-runners/internal/configuration"
)

// The folders of the runner system. They have the same path in the outer machine
// and in the container of the runner system, because the Docker of the outer
// machine takes a path from both.
const (
	// Programs holds the programs of the runner system. It is read-only.
	Programs = "/opt/runner-system"
	// Kept holds what stays between two starts.
	Kept = "/var/lib/runner-system"
	// HandedOver holds what Start hands over, in the container of the runner
	// system.
	HandedOver = "/run/handed-over"
	// Environment is the name of the image of the basic environment.
	Environment = "basic-environment"
)

const (
	// system is the name of the container of the runner system in the outer
	// machine.
	system = "runner-system"
	// socket is where the Docker of the outer machine listens, inside it.
	socket = "/run/user/1000/docker.sock"
	// memory is a folder of the outer machine that lies only in its memory.
	memory = "/dev/shm/runner-system"
	// numbers is how many user numbers the outer machine gets: the 465536 of
	// the machine of a runner, and the 100000 before them.
	numbers = "565536"
	// label marks the volume of a runner system.
	label = "company-self-hosted-runners.runner-system"
)

// Place is the place of one runner system.
type Place struct {
	// Name is the name of the outer machine and of the volume.
	Name string
	// Programs is the folder with the programs, in the image of this command.
	Programs string
	// EnvironmentFile is the file with the image of the basic environment.
	EnvironmentFile string
}

// validName is what Docker takes as the name of a container and of a volume.
var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// CheckName refuses a name that Docker does not take.
func (p Place) CheckName() error {
	if !validName.MatchString(p.Name) {
		return fmt.Errorf("%q cannot be the name of a runner system; it may hold letters, digits, '_', '.' and '-'", p.Name)
	}
	return nil
}

// State is the state of the runner system.
type State int

const (
	// Gone: there is no outer machine.
	Gone State = iota
	// Ended: there is an outer machine, and the runner system in it has ended,
	// for example with the computer. The next start makes a new machine.
	Ended
	// Unfinished: the outer machine runs without the runner system. A start goes
	// on, or it was broken off.
	Unfinished
	// Running: the runner system runs, or its Docker does not say.
	Running
)

// State looks for the runner system. It fails when something else has its name.
func (p Place) State(ctx context.Context) (State, error) {
	there, err := output(docker(ctx, "ps", "--all", "--quiet", "--filter", "name=^"+regexp.QuoteMeta(p.Name)+"$"))
	if err != nil || there == "" {
		return Gone, err
	}
	// The label is the one that company-isolation-blocks gives to a machine.
	says, err := output(docker(ctx, "inspect", "--format",
		`{{index .Config.Labels "company-isolation.machine"}} {{range .Mounts}}{{if eq .Destination "`+Kept+`"}}{{.Destination}}{{end}}{{end}} {{.State.Running}}`, there))
	if err != nil {
		return Gone, err
	}
	switch says {
	case "1 " + Kept + " true":
		return p.stateOfSystem(ctx), nil
	case "1 " + Kept + " false":
		return Ended, nil
	}
	return Gone, fmt.Errorf("this computer has a container with the name %q that is not a runner system", p.Name)
}

// stateOfSystem looks for the runner system in the outer machine that runs.
func (p Place) stateOfSystem(ctx context.Context) State {
	says, err := output(p.inside(ctx, "ps", "--all", "--filter", "name=^"+system+"$", "--format", "{{.Status}}"))
	switch {
	case err != nil:
		return Running
	case says == "":
		return Unfinished
	case strings.HasPrefix(says, "Exited (0)"):
		return Ended
	}
	return Running
}

// End ends the outer machine at once, with everything that runs in it. What is
// kept stays.
func (p Place) End(ctx context.Context) error {
	_, err := output(exec.CommandContext(ctx, filepath.Join(p.Programs, "isolation/machine/machine.sh"), "end", p.Name))
	return err
}

// Volume makes the volume when it is not there, and gives the path where it lies
// on the computer.
func (p Place) Volume(ctx context.Context) (string, error) {
	if _, err := output(docker(ctx, "volume", "create", "--label", label, p.Name)); err != nil {
		return "", err
	}
	if there, err := p.hasVolume(ctx); err != nil {
		return "", err
	} else if !there {
		return "", fmt.Errorf("this computer has a Docker volume with the name %q that is not of a runner system", p.Name)
	}
	return output(docker(ctx, "volume", "inspect", "--format", "{{.Mountpoint}}", p.Name))
}

// hasVolume says whether the volume of the runner system is there.
func (p Place) hasVolume(ctx context.Context) (bool, error) {
	names, err := output(docker(ctx, "volume", "ls", "--quiet", "--filter", "label="+label, "--filter", "name=^"+regexp.QuoteMeta(p.Name)+"$"))
	return names != "", err
}

// Container is a container of the Docker of the computer.
type Container struct {
	ID string
	// Image is the id of its image, and ImageName the name that it was started
	// with.
	Image, ImageName string
}

// ThisContainer gives the container that this command runs in. Docker names a
// container to itself through the name of its host.
func ThisContainer(ctx context.Context) (Container, error) {
	self, err := os.Hostname()
	if err != nil {
		return Container{}, err
	}
	says, err := output(docker(ctx, "inspect", "--format", "{{.Id}} {{.Image}} {{.Config.Image}}", self))
	if err != nil {
		return Container{}, fmt.Errorf("this command must run in a container of the Docker that it is given: %w", err)
	}
	parts := strings.Fields(says)
	return Container{ID: parts[0], Image: parts[1], ImageName: parts[2]}, nil
}

// Images gives the names of the two images that the Docker of the computer has for
// the runner system: the one of this command, and the one of the outer machine.
func (p Place) Images(ctx context.Context) ([]string, error) {
	self, err := ThisContainer(ctx)
	if err != nil {
		return nil, err
	}
	machine, err := p.machineImage()
	return []string{self.ImageName, machine}, err
}

// Remove removes the volume with everything that was kept.
func (p Place) Remove(ctx context.Context) error {
	there, err := p.hasVolume(ctx)
	if err != nil || !there {
		return err
	}
	_, err = output(docker(ctx, "volume", "rm", p.Name))
	return err
}

// Start starts the outer machine and the runner system in it, and returns when the
// runner system answers. The volume must lie at the path folder, here and on the
// computer. When anything fails, nothing stays running.
func (p Place) Start(ctx context.Context, folder string, h HandOver) error {
	// Two starts at the same time would end each other's machine.
	lock, err := os.OpenFile(filepath.Join(folder, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another start of this runner system is going on")
	}
	state, err := p.State(ctx)
	if err != nil {
		return err
	}
	if state == Running {
		return errors.New("the runner system runs already")
	}
	if state != Gone {
		if err := p.End(ctx); err != nil {
			return err
		}
	}
	if err := p.start(ctx, folder, h); err != nil {
		ctx := context.WithoutCancel(ctx)
		if state, stateError := p.State(ctx); stateError == nil && state != Gone {
			err = errors.Join(err, p.End(ctx))
		}
		return err
	}
	return nil
}

// start does the steps of Start.
func (p Place) start(ctx context.Context, folder string, h HandOver) error {
	programs, kept := filepath.Join(folder, "programs"), filepath.Join(folder, "kept")
	if err := p.layFolders(ctx, programs, kept); err != nil {
		return err
	}
	// The program must lie on the computer, because it hands its own files to the
	// machine.
	if _, err := output(exec.CommandContext(ctx, filepath.Join(programs, "isolation/machine/machine.sh"), "start", p.Name,
		"--range", numbers,
		"--hand", programs+":"+Programs+":ro",
		"--hand", kept+":"+Kept)); err != nil {
		return err
	}
	if err := p.limit(ctx, h.Configuration.Computer.Limits); err != nil {
		return err
	}
	environment, err := os.Open(p.EnvironmentFile)
	if err != nil {
		return err
	}
	defer environment.Close()
	load := p.inside(ctx, "load")
	load.Stdin = environment
	if _, err := output(load); err != nil {
		return err
	}
	if err := p.handOver(ctx, h); err != nil {
		return err
	}
	return p.startSystem(ctx)
}

// layFolders puts the programs of this version and the folder that is kept into
// the volume.
func (p Place) layFolders(ctx context.Context, programs, kept string) error {
	if err := os.RemoveAll(programs); err != nil {
		return err
	}
	if _, err := output(exec.CommandContext(ctx, "cp", "-R", p.Programs, programs)); err != nil {
		return err
	}
	if err := os.MkdirAll(kept, 0o700); err != nil {
		return err
	}
	// Root in a container of the outer machine is this user number outside.
	return os.Chown(kept, 1000, 1000)
}

// limit sets how much of the computer the outer machine may use, with everything
// in it.
func (p Place) limit(ctx context.Context, limits configuration.Limits) error {
	var options []string
	if limits.Processors > 0 {
		options = append(options, "--cpus", strconv.FormatFloat(limits.Processors, 'f', -1, 64))
	}
	if limits.MemoryBytes > 0 {
		// The second option counts both kinds of memory together. So no more
		// memory comes from the disk.
		memory := strconv.FormatInt(limits.MemoryBytes, 10)
		options = append(options, "--memory", memory, "--memory-swap", memory)
	}
	if options == nil {
		return nil
	}
	if _, err := output(docker(ctx, append(append([]string{"update"}, options...), p.Name)...)); err != nil {
		return fmt.Errorf("setting the limits of the computer: %w", err)
	}
	return nil
}

// HandOver is what the runner system gets at its start.
type HandOver struct {
	Configuration configuration.Configuration
	// Key is the private key of the app.
	Key []byte
}

// The files in the folder HandedOver.
const (
	configurationFile = "configuration.json"
	keyFile           = "app-key.pem"
)

// handOver writes the configuration and the key into the memory of the outer
// machine, so the key does not come onto its disk.
func (p Place) handOver(ctx context.Context, h HandOver) error {
	h.Configuration.GitHub.App.PrivateKeyFile = HandedOver + "/" + keyFile
	c, err := json.Marshal(h.Configuration)
	if err != nil {
		return err
	}
	for name, content := range map[string][]byte{configurationFile: c, keyFile: h.Key} {
		write := docker(ctx, "exec", "--interactive", "--user", "1000:1000", p.Name,
			"sh", "-c", `umask 077 && mkdir -p "$1" && cat > "$1/$2"`, "hand-over", memory, name)
		write.Stdin = bytes.NewReader(content)
		if _, err := output(write); err != nil {
			return err
		}
	}
	return nil
}

// ReadConfiguration reads the configuration that was handed over, inside the
// container of the runner system. It names the file with the key.
func ReadConfiguration() (configuration.Configuration, error) {
	var c configuration.Configuration
	content, err := os.ReadFile(filepath.Join(HandedOver, configurationFile))
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(content, &c)
}

// startSystem starts the container of the runner system and waits for its answer.
// It uses the image of the machines, which holds the docker command.
func (p Place) startSystem(ctx context.Context) error {
	image, err := p.machineImage()
	if err != nil {
		return err
	}
	if _, err := output(p.inside(ctx, "run", "--detach", "--name", system,
		"--restart", "on-failure", "--log-driver", "local", "--user", "0:0",
		"--volume", socket+":/var/run/docker.sock",
		"--volume", Programs+":"+Programs+":ro",
		"--volume", Kept+":"+Kept,
		"--volume", memory+":"+HandedOver+":ro",
		"--volume", "/run/machine-cgroup-parent:/run/machine-cgroup-parent:ro",
		"--entrypoint", Programs+"/runner-system", image, "keep")); err != nil {
		return err
	}
	if err := p.Ask(ctx, os.Stdout, "ready"); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		says, _ := p.inside(ctx, "logs", "--tail", "5", system).CombinedOutput()
		return fmt.Errorf("the runner system ended at its start:\n%s", bytes.TrimSpace(says))
	}
	return nil
}

// imageOfMachines finds the image in the program of company-isolation-blocks.
var imageOfMachines = regexp.MustCompile(`(?m)^image=(\S+)$`)

// machineImage gives the image that every machine is made of.
func (p Place) machineImage() (string, error) {
	program, err := os.ReadFile(filepath.Join(p.Programs, "isolation/machine/machine.sh"))
	if err != nil {
		return "", err
	}
	found := imageOfMachines.FindSubmatch(program)
	if found == nil {
		return "", errors.New("the program of company-isolation-blocks names no image")
	}
	return string(found[1]), nil
}

// Ask runs a command of the runner system in its container. The answer goes to
// out, and the message of a failure becomes the error.
func (p Place) Ask(ctx context.Context, out io.Writer, arguments ...string) error {
	ask := p.inside(ctx, append([]string{"exec", system, Programs + "/runner-system", "ask"}, arguments...)...)
	var says bytes.Buffer
	ask.Stdout, ask.Stderr = out, &says
	if err := ask.Run(); err != nil {
		if says.Len() > 0 {
			return errors.New(strings.TrimSpace(says.String()))
		}
		return err
	}
	return nil
}

// Logs writes the log of the runner system to out.
func (p Place) Logs(ctx context.Context, out io.Writer) error {
	logs := p.inside(ctx, "logs", system)
	logs.Stdout, logs.Stderr = out, out
	return logs.Run()
}

// inside is a docker command for the Docker of the outer machine.
func (p Place) inside(ctx context.Context, arguments ...string) *exec.Cmd {
	return docker(ctx, append([]string{"exec", "--interactive", "--env", "DOCKER_HOST=unix://" + socket, p.Name, "docker"}, arguments...)...)
}

// docker is a docker command for the Docker of the computer.
func docker(ctx context.Context, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", arguments...)
}

// output runs a command and returns its output. An error carries what the command
// said about it.
func output(command *exec.Cmd) (string, error) {
	var says bytes.Buffer
	command.Stderr = &says
	out, err := command.Output()
	if err != nil {
		err = fmt.Errorf("%s: %w: %s", filepath.Base(command.Path), err, strings.TrimSpace(says.String()))
	}
	return strings.TrimSpace(string(out)), err
}
