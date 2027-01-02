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

## More

- [How the runners are registered](docs/registration.md)
- [Places on a fixed version](docs/fixed-versions.md)
