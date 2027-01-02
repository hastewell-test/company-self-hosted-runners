# How a runner works

This page says what a runner is made of, what a job finds on it, and what is kept or thrown away.

## Every runner has a machine of its own

A runner stands behind a wall of its own: a machine of `company-isolation-blocks`. The machine is a container on the computer that holds a Docker without root rights. What runs inside it cannot reach the computer, the local network or another runner. The internet stays open.

In the Docker of the machine runs one container, which is made from the basic environment. The runner application of GitHub runs directly in it, and so does every job.

The container has full rights, and the job may become root with `sudo`. These rights end at the wall, because root in the machine is an ordinary user of the computer.

## A job has the rights and the Docker that it has on a runner of GitHub

- The job is the user `runner`, and `sudo` needs no password. So it can install programs.
- The runner has a Docker of its own. A published port answers at `127.0.0.1`, every folder of the runner can be given to a container, and a limit for the memory or the processors of a container holds.
- A job with `container:` and its services run in this Docker too.
- One more machine of `company-isolation-blocks` starts on the runner. Its control group is given with `--cgroup`, below the one that `/run/machine-cgroup-parent` names.

The Docker of the runner is started from the programs of the machine around it, so its version is named in one place, `company-isolation-blocks`. When this Docker ends, the job goes on, and the Docker starts again.

To the outside, the runner application prints only which job began and how it ended. Its own detailed log holds what GitHub sends for a job, so it stays inside the runner.

## The two kinds of runners

Each place for a runner is a slot. A slot always works in the same way: its machine starts, a runner is registered for one job, it takes the job, and the next runner is registered. Whenever the runner of a slot is gone, the slot is filled again. When something fails, the slot tries again after one second, and each further failure doubles this time up to one minute. At least 10 seconds lie between two registrations of a slot, so that one slot never uses up the requests that GitHub allows for all of them.

- **An ephemeral slot** gets a new machine after every job. Everything of the old one is removed first: the files, the images and the containers of the job.
- **A persisted slot** keeps its machine. Installed programs, files, images and containers of a job are there for the next one. They lie in the data folder of the slot, so they are also there after the machine was stopped or the computer was switched off.

On a persisted runner, one job can also leave a program running. The runner application ends the programs of a job that it finds, but a job with full rights can hide one from it. Such a program can read what the next job does, with its secrets. So let only jobs share a persisted runner that may know each other's secrets.

## How jobs share a working folder

The [README](../README.md#jobs-that-share-a-working-folder) says how a job uses a named folder. This is what happens on the runner.

The runner application keeps the working folder of a repository at `_work/<repository>/<repository>`. The path is the same for every job, and the application hands it to the steps, the actions and the job containers before the first step runs. So a named folder does not get a path of its own. It takes the place of the folder above the working folder:

```
_work/tools/                    the folder in use, with the working folder tools/ in it
_work/@named/tools/issue-12/    a named folder that waits
```

`work-folder use issue-12` exchanges these two. The kernel does it in one step, so a job that is stopped in the middle never leaves the place empty. Before every job, the runner exchanges them back, so each job starts with the normal folder. The runner does this at the start of a job and not at the end, because a job that was killed has no end.

While a named folder is in use, the normal folder waits in its place, with a file `.normal-folder` in it. This is how the runner finds it again. The job has nothing to do with that place. So it may empty its own folder, with the hidden files, and the next job still gets the normal one. Each named folder also holds a file `.work-folder`.

These two signs stop fitting together only when a job changes files in `_work/@named`, or puts a file `.work-folder` next to the normal working folder. Then the runner does not guess which folder is the normal one. At the start of the next job it sets every folder in doubt aside, below `_work/@set-aside`, and the job gets a new and empty folder. The log of the job says where the others lie. Nothing in them is lost, and no job gets them again. They stay there, and take space on the disk, until a job or a person removes them.

Three limits stay:

- When the start of a job fails for another reason, the folder of the last job stays in its place. GitHub's runner application marks such a job as failed and skips its ordinary steps, but it still runs the steps with `if: always()` or `if: failure()`, and they work in that folder. The start fails for example when the disk of the runner is broken, or when a job left a plain file in `_work/@named/<repository>`, where only folders belong.
- A job that removes everything in `_work` also removes the signs. What it writes into its working folder after that counts as the normal folder.
- All this protects against a mistake of a job. It does not stop a job that wants to reach the folder of another one, because a job with full rights can change everything on its runner.

GitHub shows the layout of `_work` in an example, and promises it nowhere. When a new version of the runner application changes it, `work-folder use` stops with a message, and the jobs that name no folder go on.

## When the runner system is replaced

A new version of the runner system does not replace the container of a persisted runner, because that would throw away what the jobs installed. So GitHub's runner application in this container also stays the one that it was made with, and it does not update itself. GitHub gives no jobs any more to an application that was not renewed within 63 days after a newer version came out. Until the runner system renews it itself, a persisted runner gets a newer one only when its data folder is removed.

The programs of the runner system itself are handed in from outside at every start of a machine. A job cannot change them on the computer, so every other runner and every new machine gets them unchanged. Inside its own persisted runner, a job with full rights can change what the next jobs start with, also the programs of its container. Such a change stays until the data folder of the runner is removed.
