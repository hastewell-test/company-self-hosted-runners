# How the runner system runs on the computer

This page says where the runner system lives on the computer, what its commands do there, and what is kept.

## One outer machine holds everything

The runner system runs in an outer machine, which is a machine of `company-isolation-blocks`. It is the only container of the runner system in the Docker of the computer. In its own Docker run the program of the runner system and the machines of the runners, and there lie the images that they are made of:

```
the computer
  the outer machine                  one container, with the name of the runner system
    the program of the runner system
    the machine of a runner          one for each slot
      the container of the runner    here runs a job
```

So a job has two walls around it: the one of its own machine, and the one of the outer machine. Neither lets it reach the computer, the local network or another runner.

The program of the runner system steers the Docker of the outer machine, and not the one of the computer. Only a command of the person gets the Docker of the computer, for as long as the command runs. `start` needs it to make the outer machine, and the others need it to reach the program inside.

The two limits of the configuration hold for the outer machine. So they hold for everything in it together, and a job cannot pass them.

## What is kept between two starts

One Docker volume has the name of the runner system. It holds the files of the persisted runners and the record of the registered runners. It also holds the programs of the version that was started last, which the outer machine only reads.

Everything else ends with the outer machine. Each start makes a new one, and its Docker starts empty. So nothing piles up there over the weeks, and a start after a hard stop is the same as every other one.

The key of the app lies only in the memory of the outer machine. No runner gets it.

## What the commands do

- **`start`** checks the configuration, makes the outer machine, and returns when the program inside has talked to GitHub. When something fails, it says why and ends the outer machine again. When the program ends later by a failure of its own, the Docker of the outer machine starts it again. It then ends the machines of the runners that it finds, because it lost the connection to them, and fills its slots anew.
- **`stop`** closes every slot. A runner that waits for a job is removed from GitHub first, and then its machine ends. A runner that has a job may finish it. The stop has no end of its own, so it can take as long as the longest job. It also waits while GitHub does not answer, because it cannot know then whether a runner has a job, and the log says so. It goes on when you leave the command, and a second `stop` waits for the same end.
- **`stop --force`** ends everything at once. When the program inside does not answer within a minute, the outer machine ends all the same.
- **`reset`** closes one slot in the same way, removes the files of its runner, and fills the slot again.

Each start fetches the image of the machines from Docker Hub once more, for the Docker of the outer machine. So a start needs the internet.

## The path of the volume

The outer machine gets two folders of the volume, and Docker takes a folder only by its path on the computer. The command asks Docker for this path. This works with a Docker that keeps its volumes in a folder of its own, which is the normal case. A volume with another driver does not work.

## The log

The log holds what the runner system says and what the runner application prints on each runner. A line of a runner starts with the name of its slot and a vertical bar. A job can decide what stands in such a line. So characters that do not show are replaced by `?`, and a long line is cut. Docker keeps at most the newest 100 MB of the log.
