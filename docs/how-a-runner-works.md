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

`work-folder use issue-12` exchanges these two. The kernel does it in one step, so a job that is stopped in the middle never leaves the place empty.

The content of these folders belongs to the jobs, so the runner keeps nothing of its own in it. What a folder is stands in a label on the folder itself, an extended attribute of the file system (`user.work-folder`). The normal folder has one too. A job can empty a folder, with the hidden files, and the label stays. A label names the number of its folder, so it is not valid on a copy.

Before the runner asks GitHub for a job, it puts the normal folder of every repository back that it recognizes, by a label or by the layout of its folders. It does this then, and not at the end of a job, because a job that was killed has no end. When it fails, the runner takes no job. Its machine ends and starts again, the log of the runner system says why, and the runner tries again. So the folder of a name does not lie in the place of a normal one any more when a job starts. At the start of a job, the runner does the same once more for the repository of this job, whether it recognized it before or not.

The runner gives a folder without a valid label to no job, unless it is empty. It moves it below `_work/@set-aside`, like everything else that lies where only folders of the runner belong, such as a file or a link. The log of the next job of the same repository says where it lies. When it belongs to no repository, the log of the next job of any repository says so. Nothing in it is lost. It stays there, and takes space on the disk, until a cleanup job removes it with `work-folder remove-set-aside`, as the README shows. What belongs to a repository that was renamed or deleted stays until somebody removes it by hand.

These limits stay:

- The runner looks at the folders and not at their content. When a job copies or moves files from a named folder into the normal one, or leaves a link to them there, the later jobs find them. A mount that a job leaves in the place of its working folder looks like an ordinary folder too, until the machine of the runner starts again.
- The normal folder can be lost, and then the next job that names no folder starts with an empty one. This happens when a job removes `_work/<repository>` while it works in the normal folder, or `_work/@named` while it works in a named one. It also happens when a job copies a whole folder over the normal one with all its attributes, as `cp -a` does. Then the old content is set aside.
- The labels do not survive a copy of the data folder of a runner, because the copies have other numbers. Then every folder is set aside.
- A program that a job leaves running can still change the folders after the runner put them back.
- When the program that runs at the start of a job fails, GitHub's runner application skips the ordinary steps, but it still runs the steps with `if: always()` or `if: failure()`. They work in the normal folder, also in a job that wanted to name another one.
- When an earlier job left a link or a filled folder without a label at `_work/<repository>`, and nothing else shows the runner that this is a repository, it is set aside only at the start of the next job of this repository. If that start fails, the steps that still run work with what lies there.
- When a job leaves a plain file, or a link to nothing, at `_work/<repository>` and the repository has no named folder on this runner, every later job of this repository fails there before its first step, until somebody removes it.
- An empty folder that a job leaves among the folders in `_work/@named` stays there, and no log names it. It looks like the one that is left when the last named folder of a repository was removed.
- When a job keeps a folder `_work/<name>` with something of the same name in it, such as a program `build` in `_work/build`, the runner takes it for the folder of a repository. It can set the whole folder aside. No job is told, and somebody must remove it by hand.
- All this protects against a mistake of a job. It does not stop a job that wants to reach the folder of another one, because a job with full rights can change everything on its runner, also a label. What was set aside can be read by every later job too.
- The file system below `_work` must keep extended attributes, and the numbers of its folders must stay the same after a new start. This was tried with ext4. The documentation of Linux says that XFS and Btrfs keep these attributes as well. Without the attributes, no runner takes a job, also no ephemeral one, and the log of the runner system says why. When the numbers change, every folder is set aside at every start.

GitHub shows the layout of `_work` in an example, and promises it nowhere. When a new version of the runner application changes it, `work-folder use` stops with a message, and the jobs that name no folder go on.

## When the runner system is replaced

A new version of the runner system does not replace the container of a persisted runner, because that would throw away what the jobs installed. So GitHub's runner application in this container also stays the one that it was made with, and it does not update itself. GitHub gives no jobs any more to an application that was not renewed within 63 days after a newer version came out. Until the runner system renews it itself, a persisted runner gets a newer one only when its data folder is removed.

The programs of the runner system itself are handed in from outside at every start of a machine. A job cannot change them on the computer, so every other runner and every new machine gets them unchanged. Inside its own persisted runner, a job with full rights can change what the next jobs start with, also the programs of its container. Such a change stays until the data folder of the runner is removed.
