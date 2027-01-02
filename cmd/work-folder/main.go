// Command work-folder is what a job calls to work in a folder that it names.
//
//	work-folder use <name>      works in the folder with this name from now on
//	work-folder remove <name>   removes the folder with everything in it
//	work-folder put-back        puts the normal folder back; runs before each job
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"company-self-hosted-runners/internal/workfolder"
)

// main runs the command and says why it failed.
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "work-folder:", err)
		os.Exit(1)
	}
}

// run carries out one command for the working folder of the job.
func run(arguments []string) error {
	place, err := workfolder.PlaceOf(os.Getenv("GITHUB_WORKSPACE"))
	if len(arguments) == 1 && arguments[0] == "put-back" {
		if err != nil {
			// No named folder can lie at such a place, so a job that names
			// none is not stopped.
			fmt.Fprintln(os.Stderr, "work-folder: no job can name a folder now:", err)
			return nil
		}
		setAside, err := place.PutBack()
		if setAside != "" {
			fmt.Fprintln(os.Stderr, "work-folder: an earlier job mixed up the folders of this repository on this runner. What was in doubt is not given to any job any more and lies in", setAside)
		}
		return err
	}
	if err != nil {
		return err
	}
	if len(arguments) != 2 {
		return errors.New("usage: work-folder use <name> | work-folder remove <name>")
	}
	name, err := workfolder.ParseName(arguments[1])
	if err != nil {
		return err
	}
	switch arguments[0] {
	case "use":
		return place.Use(name)
	case "remove":
		if os.Geteuid() != 0 {
			return asRoot(arguments)
		}
		return place.Remove(name)
	}
	return fmt.Errorf("unknown command %q", arguments[0])
}

// asRoot runs this command once more as root, because a job may have left
// files of other users in the folder.
func asRoot(arguments []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	command := exec.Command("sudo", append([]string{"--non-interactive", "--preserve-env=GITHUB_WORKSPACE", self}, arguments...)...)
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	return command.Run()
}
