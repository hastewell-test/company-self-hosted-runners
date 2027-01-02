# Places on a fixed version

Each place below names one version of something that the runner system or
its tests rely on. Each place has a test that fails when a new version behaves
differently from what the runner system relies on.

GitHub's runner application comes with the runner image, in the version of that
image. The runner system relies on three things in it that GitHub may change:
the layout of its working folder, the variable
`ACTIONS_RUNNER_HOOK_JOB_STARTED`, and the path `/__w` in a job container. The
workflow `jobs-on-a-runner.yml` covers them with real jobs. It runs while the
repository is private, because a runner group does not offer its runners to
public repositories unless it is told to.

| Place | What is fixed | The test that covers it |
| --- | --- | --- |
| `go.mod`, line `go` | The version of Go | Every test builds the code with it |
| `go.mod`, `go.yaml.in/yaml/v3` | The reader of the configuration file | `tests/configuration.bats`: the strict reading, the defaults and the refused forms |
| `go.mod`, `github.com/distribution/reference` | The reader of image names | `tests/configuration.bats`: the names of fetched and built images |
| `go.mod`, `github.com/golang-jwt/jwt/v5` | The app token | `tests/github-access.bats`: the key makes a token, a wrong key is refused |
| `go.mod`, `github.com/google/go-github/v94` | The client of the GitHub REST API | `tests/github-access.bats` and `tests/registration.bats` |
| `go.mod`, `golang.org/x/oauth2` | The renewal of the tokens | `tests/github-access.bats`: a token is used until it ends, and then renewed |
| `go.mod`, the modules marked `indirect` | What the modules above need themselves | The tests of the modules above |
| `go.mod`, `golang.org/x/sys` | The exchange of two folders | `tests/work-folder.bats` |
| `images/basic-environment/Dockerfile`, `FROM` | GitHub's runner image, by tag and digest | `tests/basic-environment.bats` |
| `.github/workflows/tests.yml`, `actions/checkout` | The checkout of the tests | The test workflow itself |
| `.github/workflows/tests.yml`, `actions/setup-go` | The Go of the tests | The test workflow itself |
| `.github/workflows/tests.yml`, `company-isolation-blocks` | The machine of every runner | `tests/runner.bats` and `tests/slots.bats` |
| `.github/workflows/jobs-on-a-runner.yml`, `actions/checkout`, `busybox` and `node` | The checkout in a named folder, and the images of the jobs | The workflow itself |
| `tests/runners.bash`, `busybox` and `registry` | The images that the tests use | `tests/runner.bats` |
| `.github/workflows/tests.yml`, Bats | The test tool | The test workflow itself |
