# Places on a fixed version

Each place below names one version of something that the runner system or
its tests rely on. Each place has a test that fails when a new version behaves
differently from what the runner system relies on.

GitHub's runner application comes with the runner image, in the version of that
image. The runner system relies on these things in it, which GitHub shows or
uses but does not promise:

| What | What happens when it changes | The test that covers it |
| --- | --- | --- |
| The variable `ACTIONS_RUNNER_INPUT_JITCONFIG` hands the registration over, in place of the documented argument `--jitconfig`, so that no command line shows it | No runner takes a job | `tests/registration.bats`: the test of the registration without a command line |
| Without the variable `ACTIONS_RUNNER_PRINT_LOG_TO_STDOUT`, the application does not print its own log, which holds the contents of jobs | This log comes out of the runner | The same test, and `tests/offer-runners.sh` with real jobs |
| The working folder of a job lies at `<work>/<repository>/<repository>` | Only the jobs that ask for a folder stop | `jobs-on-a-runner.yml` |
| The folder of the work lies at `/__w` in a job container | A job container does not find the command `work-folder` | `jobs-on-a-runner.yml` |

It also relies on the variable `ACTIONS_RUNNER_HOOK_JOB_STARTED`, which GitHub
documents. The workflow `jobs-on-a-runner.yml` covers it with real jobs. It runs
while the repository is private, because a runner group does not offer its
runners to public repositories unless it is told to.

| Place | What is fixed | The test that covers it |
| --- | --- | --- |
| `go.mod`, line `go` | The version of Go | Every test builds the code with it |
| `go.mod`, `go.yaml.in/yaml/v3` | The reader of the configuration file | `tests/configuration.bats`: the strict reading, the defaults and the refused forms |
| `go.mod`, `github.com/distribution/reference` | The reader of image names | `tests/configuration.bats`: the names of fetched and built images |
| `go.mod`, `github.com/golang-jwt/jwt/v5` | The app token | `tests/github-access.bats`: the key makes a token, a wrong key is refused |
| `go.mod`, `github.com/google/go-github/v94` | The client of the GitHub REST API | `tests/github-access.bats` and `tests/registration.bats` |
| `go.mod`, `golang.org/x/oauth2` | The renewal of the tokens | `tests/github-access.bats`: a token is used until it ends, and then renewed |
| `go.mod`, the modules marked `indirect` | What the modules above need themselves | The tests of the modules above |
| `go.mod`, `golang.org/x/sys` | The exchange of two folders, and the labels on them | `tests/work-folder.bats` |
| `images/basic-environment/Dockerfile`, `FROM` | GitHub's runner image, by tag and digest | `tests/basic-environment.bats` |
| `images/runner-system/Dockerfile`, `FROM` | The image with the docker command, by tag and digest | `tests/commands.bats` |
| `.github/workflows/publish.yml`, the two actions and `company-isolation-blocks` | The same versions as in `tests.yml` | `tests/fixed-versions.bats` |
| `.github/workflows/tests.yml`, `actions/checkout` | The checkout of the tests | The test workflow itself |
| `.github/workflows/tests.yml`, `actions/setup-go` | The Go of the tests | The test workflow itself |
| `.github/workflows/tests.yml`, `company-isolation-blocks` | The machine of every runner | `tests/runner.bats`, `tests/slots.bats`, `tests/operation.bats` and `tests/commands.bats` |
| `.github/workflows/jobs-on-a-runner.yml`, `actions/checkout`, `busybox` and `node` | The checkout in a named folder, and the images of the jobs, by tag and digest | The workflow itself |
| `tests/runners.bash`, `busybox` and `registry` | The images that the tests use, by tag and digest | `tests/runner.bats` |
| `.github/workflows/tests.yml`, Bats | The test tool | The test workflow itself |
