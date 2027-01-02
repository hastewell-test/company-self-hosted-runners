// Command job-chain is what a job calls to work in the folder of its chain.
//
//	job-chain use <name>      works in the folder of the chain from now on
//	job-chain remove <name>   removes the chain with everything in its folder
//	job-chain put-back        puts the normal folder back; runs before each job
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"company-self-hosted-runners/internal/chain"
)

// main runs the command and says why it failed.
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "job-chain:", err)
		os.Exit(1)
	}
}

// run carries out one command in the working folder of the job.
func run(arguments []string) error {
	place, err := chain.PlaceOf(os.Getenv("GITHUB_WORKSPACE"))
	if len(arguments) == 1 && arguments[0] == "put-back" {
		if err != nil {
			// No chain can lie at such a place, so a job that names no chain
			// is not stopped.
			fmt.Fprintln(os.Stderr, "job-chain: no job can use a chain:", err)
			return nil
		}
		return place.PutBack()
	}
	if err != nil {
		return err
	}
	if len(arguments) != 2 {
		return errors.New("usage: job-chain use <name> | job-chain remove <name>")
	}
	name, err := chain.ParseName(arguments[1])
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
