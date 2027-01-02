// Command work-folder is what a job calls to work in a folder that it names.
//
//	work-folder use <name>      works in the folder with this name from now on
//	work-folder remove <name>   removes the folder with everything in it
//	work-folder remove-set-aside <days>
//	                            removes what the runner set aside at least so
//	                            many days ago
//
// The runner itself calls it with
//
//	work-folder put-back <work>   puts the normal folder of every repository
//	                              back, before the runner asks for a job
//	work-folder put-back          does it for the repository of a job that starts
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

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
	if len(arguments) == 2 && arguments[0] == "put-back" {
		return workfolder.PutBackAll(arguments[1])
	}
	place, err := workfolder.PlaceOf(os.Getenv("GITHUB_WORKSPACE"))
	if len(arguments) == 1 && arguments[0] == "put-back" {
		if err != nil {
			// No named folder can lie at such a place, so a job that names
			// none is not stopped.
			fmt.Fprintln(os.Stderr, "work-folder: no job can name a folder now:", err)
			return nil
		}
		setAside, err := place.PutBack()
		for _, folder := range setAside {
			fmt.Fprintln(os.Stderr, "work-folder: an earlier job mixed up the folders on this runner. What the runner could not assign is not given to any job any more. Until a cleanup job removes it, it lies in", folder)
		}
		return err
	}
	if err != nil {
		return err
	}
	if len(arguments) != 2 {
		return errors.New("usage: work-folder use <name> | work-folder remove <name> | work-folder remove-set-aside <days>")
	}
	if arguments[0] == "remove-set-aside" {
		return removeSetAside(place, arguments)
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

// removeSetAside removes what was set aside long enough ago, and prints it.
func removeSetAside(place workfolder.Place, arguments []string) error {
	days, err := strconv.ParseUint(arguments[1], 10, 16)
	if err != nil {
		return fmt.Errorf("the number of days is not a whole number from 0 to 65535: %q", arguments[1])
	}
	if os.Geteuid() != 0 {
		return asRoot(arguments)
	}
	removed, err := place.RemoveSetAside(time.Duration(days) * 24 * time.Hour)
	for _, folder := range removed {
		fmt.Println("removed", folder)
	}
	return err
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
