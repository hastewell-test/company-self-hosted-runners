# company-self-hosted-runners

The runner system offers runners for the jobs of GitHub workflows, on a computer of your own. You write one configuration file, which says how many runners the computer offers, how they are described, and where on GitHub they appear.

There are two kinds of runners. An ephemeral runner takes one job and is then gone, and a fresh one takes its place. A persisted runner is kept and takes job after job, like a computer that stays.

The command that starts and stops the whole runner system is not part of this repository yet. What is here reads and checks the configuration, registers the runners on GitHub, builds the environment that they run in, and keeps each place for a runner filled.

## What you need on GitHub

The runner system registers its runners with the key of a GitHub App. The app is installed at the place where the runners appear, and it needs one permission there:

- For an organization: the organization permission "Self-hosted runners", with read and write.
- For one repository: the repository permission "Administration", with read and write. GitHub has no narrower permission for this. It also allows deleting or transferring that repository, so protect this key with care.

## The configuration file

The configuration is one YAML file. This example shows every setting:

```yaml
# Where the runners appear on GitHub: an organization, or one repository.
github:
  organization: acme
  # repository: acme/tools
  runner-group: Default
  app:
    client-id: Iv23liExampleClientId
    private-key-file: app-private-key.pem

# What describes the runners.
runners:
  owner: octocat
  labels:
    - large-disk
  github-default-labels: false

# How many runners the computer offers, and of which kind.
slots:
  ephemeral: 3
  persisted:
    - name: build-1
    - name: build-2

# The behavior on the computer.
computer:
  start-with-computer: true
  limits:
    processors: 4
    memory: 8GiB

# The cache.
cache:
  size: 50GiB
  logins:
    - registry: ghcr.io
      username: octocat
      token-file: ghcr-token.txt
  named-images:
    fetched:
      - name: ghcr.io/acme/tool
      - name: ghcr.io/acme/builder:2.4
    built:
      - name: registry.acme.internal/base-tools
        recipe: recipes/base-tools/Dockerfile
```

A setting that the runner system does not know stops the start with a message that names it, so a misspelled setting never goes unnoticed. A path is taken from the folder of the configuration file, unless it is absolute.

| Setting | What it says | When it is left out |
| --- | --- | --- |
| `github.organization` or `github.repository` | The place where the runners appear. Exactly one of the two is given. | The start stops |
| `github.runner-group` | The runner group of the organization. A repository has no runner groups. | `Default` |
| `github.app.client-id` | The client ID of the GitHub App | The start stops |
| `github.app.private-key-file` | The file with the private key of the app | The start stops |
| `runners.owner` | The user or the organization that the runners are offered for | The runners name no owner |
| `runners.labels` | Labels of your own | The runners carry only the labels that the runner system makes |
| `runners.github-default-labels` | Whether the runners also carry GitHub's default labels: `self-hosted`, the operating system and the kind of processor | `false` |
| `slots.ephemeral` | The number of ephemeral runners. There must be at least one slot of either kind. | The start stops |
| `slots.persisted` | One entry with a `name` for each persisted runner. A name has at most 37 characters and none of `"/:<>\*?` or the vertical bar. | There is no persisted runner |
| `computer.start-with-computer` | Whether the runner system starts again when the computer starts | `false` |
| `computer.limits.processors` | The number of processors that the whole runner system may use | No limit |
| `computer.limits.memory` | The memory that the whole runner system may use | No limit |
| `cache.size` | The largest size of the cache | The default of the cache |
| `cache.logins` | One login for each private registry: `registry`, `username`, and `token-file`, the file with the token | There is no login |
| `cache.named-images.fetched` | Images that the cache fetches. A name alone opens every version to the jobs. A name with a tag or a digest opens only that version. | There is no such image |
| `cache.named-images.built` | Images that the runner system builds: a `name`, and the `recipe` that it is built from. The name starts with a registry host, such as `docker.io/`. | There is no such image |

A size is a whole number with one of the units `B`, `KiB`, `MiB`, `GiB` or `TiB`.

## The labels of the runners

A workflow sends a job to a runner by naming labels. The runner system makes these labels itself:

| Label | Which runners carry it |
| --- | --- |
| `owner:<login>` | All, when `runners.owner` is set |
| `kind:ephemeral` or `kind:persisted` | The runners of that kind |
| `processor:x64` or `processor:arm64` | All, by the processor of the computer |
| `runner:<name>` | Only the persisted runner with that name |

For example, this job asks for any ephemeral runner that is offered for `octocat`:

```yaml
runs-on: ["owner:octocat", "kind:ephemeral"]
```

Your own labels stand next to them. A label of your own may not start with `owner:`, `kind:`, `processor:` or `runner:`.

## Jobs that share a working folder

Jobs that run on the same persisted runner can share a working folder, for example all jobs that work on one issue. Such a job names the folder in its first step:

```yaml
jobs:
  work-on-the-issue:
    runs-on: ["runner:build-1"]
    steps:
      - run: work-folder use "$FOLDER"
        env:
          FOLDER: issue-${{ github.event.issue.number }}
      - run: git status
```

From the next step on, the working folder of the job is the named folder. It is new and empty at first, and each later job that names it finds everything there as the last one left it. That includes what a job laid next to the working folder, for example in `../`. The path of the working folder does not change.

A job that names no folder gets the normal working folder of the repository, as on every runner. Jobs of another repository get another folder, also for the same name.

When a folder is not needed any more, a job on the same runner removes it with everything in it:

```yaml
      - run: work-folder remove "issue-12"
```

When a job damages these folders by mistake, the runner moves what it cannot assign to a place where no job gets it. The log of the next job of the same repository names the place, or the log of the next job of any repository when a thing belongs to none. The runner never removes these things by itself, so they take space on the disk until a job removes them. Each repository needs such a job, on every persisted runner that it uses, and the job decides how old the things must be:

```yaml
on:
  workflow_dispatch:
    inputs:
      days:
        description: Remove what was set aside at least so many days ago
        default: "7"

jobs:
  remove-what-was-set-aside:
    runs-on: ["runner:build-1"]
    steps:
      - run: work-folder remove-set-aside "$DAYS"
        env:
          DAYS: ${{ inputs.days }}
```

It removes only what belongs to the repository of the job, or to none, and prints what it removed. With `0`, the age does not matter.

These points matter when you write a job that uses a named folder:

- Name the folder in the very first step, as the last command of this step. The shell that runs the command stays in the normal folder, and so does everything that started before. Some actions have a part that runs before the first step, and that part sees the normal folder too.
- A job uses one named folder only, and it cannot remove the folder that it uses.
- A name may hold every character and has at most 255 bytes, counted in the form of a web address. There a slash takes three bytes and a letter such as `é` takes six. Give a name that comes from outside, such as the name of a branch, to the step through `env`, as above.
- In a job with `container:`, the command works when the steps run as root, which is the default of most images.
- `checkout` works in a named folder as usual. It also cleans the folder as usual: what git does not know is removed, unless you set `clean: false`.
- The folders lie on one runner. So all jobs that share a folder name the same runner with `runner:<name>`. An ephemeral runner knows the command too, but its folders are gone after the job.

## More

- [How a runner works](docs/how-a-runner-works.md)
- [How the runners are registered](docs/registration.md)
- [Places on a fixed version](docs/fixed-versions.md)
