# How a runner works

This page says what a runner is made of, what a job finds on it, and what is kept or thrown away.

## Every runner has a machine of its own

A runner stands behind a wall of its own: a machine of `company-isolation-blocks`. The machine is a container on the computer that holds a Docker without root rights. What runs inside it cannot reach the computer, the local network or another runner. The internet stays open.

In the Docker of the machine runs one container, which is made from the basic environment. The runner application of GitHub runs directly in it, and so does every job.

The container has full rights, and the job may become root with `sudo`. These rights end at the wall, because root in the machine is an ordinary user of the computer.

## A job finds what it finds on a runner of GitHub

- The job is the user `runner`, and `sudo` needs no password. So it can install programs.
- The runner has a Docker of its own. A published port answers at `127.0.0.1`, every folder of the runner can be given to a container, and a limit for the memory or the processors of a container holds.
- A job with `container:` and its services run in this Docker too.
- One more machine of `company-isolation-blocks` starts on the runner. Its control group is given with `--cgroup`, below the one that `/run/machine-cgroup-parent` names.

The Docker of the runner is started from the programs of the machine around it, so its version is named in one place, `company-isolation-blocks`. When this Docker ends, the job goes on, and the Docker starts again.

## The two kinds of runners

Each place for a runner is a slot. A slot always works in the same way: its machine starts, a runner is registered for one job, it takes the job, and the next runner is registered. Whenever the runner of a slot is gone, the slot is filled again. When something fails, the slot tries again after one second, and each further failure doubles this time up to one minute.

- **An ephemeral slot** gets a new machine after every job. Everything of the old one is removed first: the files, the images and the containers of the job.
- **A persisted slot** keeps its machine. Installed programs, files, images and containers of a job are there for the next one. They lie in the data folder of the slot, so they are also there after the machine was stopped or the computer was switched off.

On a persisted runner, one job can also leave a program running. The runner application ends the programs of a job that it finds, but a job with full rights can hide one from it. Such a program can read what the next job does, with its secrets. So let only jobs share a persisted runner that may know each other's secrets.

A new version of the runner system does not replace the container of a persisted runner, because that would throw away what the jobs installed. The programs of the runner system itself are handed in from outside at every start, and a job cannot change them.
