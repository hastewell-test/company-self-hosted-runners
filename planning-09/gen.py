#!/usr/bin/env python3
"""Writes the workflow of the test of planning piece 09.

usage: gen.py COMMIT   (the commit that holds the test actions of planning-09/)
The same list of jobs runs on three kept runners, one after another on each:
  w   the step of the workflow does everything, and nothing puts the normal folder back
  wr  the same, and the last step of a job of a chain puts the normal folder back
  r   the step calls a command of the runner, and the runner puts the normal folder back before each job
The first eight jobs of the list also run on two kept machines behind a runner scale set: sw (like w) and sr (like r).
"""
import pathlib
import sys

sha = sys.argv[1]
here = pathlib.Path(__file__).resolve().parent
REPO = "hastewell-test/company-self-hosted-runners"
BRANCH = "planning/09-chain-from-a-step"
CHECKOUT = "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1"
ALPINE = "alpine@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2"


def body(name):
    lines = (here / name).read_text().splitlines()
    return [l for l in lines if not l.startswith("#!")]


def ind(lines, n):
    return "\n".join((" " * n + l) if l else "" for l in lines)


PROBE = [
    'probe() {',
    '  ws="$GITHUB_WORKSPACE"',
    '  echo "RESULT job=$GITHUB_JOB tag=$1 runner=$RUNNER_NAME user=$(id -un 2>/dev/null || id -u) GITHUB_WORKSPACE=$ws pwd=$(pwd) real=$(pwd -P) link=$( [ -L "$ws" ] && readlink "$ws" || echo no-link) content=[$(ls -A | tr \'\\n\' \' \')]"',
    '}',
]


# Does git, in a later step, still find the credential that the checkout action stored for it? Only the number of settings is printed.
CREDENTIAL = 'echo "RESULT job=$GITHUB_JOB tag=credential settings_of_the_checkout_action_that_git_finds_here=$(git config --name-only --get-regexp "^http\\..*extraheader$" | wc -l) remote_can_be_read=$(git ls-remote --heads origin >/dev/null 2>&1 && echo yes || echo no)"'


def run_step(name, lines, extra=""):
    return f"      - name: {name}\n{extra}        run: |\n{ind(lines, 10)}\n"


def chain_step(v, chain):
    if v in ("r", "sr"):
        return run_step(f"name the chain {chain} (a command of the runner)", [f"planning-09-chain {chain}"])
    return run_step(f"name the chain {chain} (the step does everything)",
                    [f"sh -s {chain} <<'PLANNING09'"] + body("chain") + ["PLANNING09"])


def restore_step(v):
    if v != "wr":
        return ""
    return run_step("put the normal folder back (the step does everything)",
                    ["sh -s <<'PLANNING09'"] + body("reset") + ["PLANNING09"], extra="        if: always()\n")


def probe_step(tag, more=()):
    return run_step(f"look ({tag})", PROBE + [f"probe {tag}"] + list(more))


def marker(name):
    return f'touch "m-$GITHUB_JOB{name}" && echo "RESULT job=$GITHUB_JOB wrote m-$GITHUB_JOB{name}" || echo "RESULT job=$GITHUB_JOB could not write m-$GITHUB_JOB{name}"'


def job(v, key, prev, steps, timeout=5, container=False):
    out = f"  {v}-{key}:\n"
    if prev:
        out += f"    needs: [{v}-{prev}]\n    if: always()\n"
    out += f'    runs-on: ["planning-09-{v}-${{{{ github.run_id }}}}"]\n    timeout-minutes: {timeout}\n'
    if container:
        out += f"    container:\n      image: {ALPINE}\n"
    out += "    steps:\n" + "".join(steps)
    return out


def jobs_for(v, count=15):
    j = []
    # 01: no chain. The first job on the runner. It marks the normal folder.
    j.append(job(v, "01-n0", None, [probe_step("no-chain", [marker("")])]))
    # 02: chain alpha, with every kind of step
    j.append(job(v, "02-a1", "01-n0", [
        chain_step(v, "alpha"),
        probe_step("script-after-the-first-step", [marker("-before-checkout")]),
        f"      - name: the checkout action\n        uses: {CHECKOUT}\n",
        probe_step("script-after-checkout", [
            'echo "RESULT job=$GITHUB_JOB git_top=$(git rev-parse --show-toplevel) git_head=$(git log -1 --format=%h)"',
            CREDENTIAL,
            marker("")]),
        "      - name: an action of the kind composite, from the fetched code\n        uses: ./planning-09/composite-action\n",
        f"      - name: an action of the kind javascript\n        uses: {REPO}/planning-09/js-action@{sha}\n",
        f"      - name: an action that runs in a container\n        uses: {REPO}/planning-09/docker-action@{sha}\n",
        run_step("a step with a working directory of its own",
                 ['echo "RESULT job=$GITHUB_JOB tag=working-directory pwd=$(pwd) real=$(pwd -P)"'],
                 extra="        working-directory: planning-09\n"),
        run_step("an expression that reads files",
                 ["echo \"RESULT job=$GITHUB_JOB tag=expression github.workspace=${{ github.workspace }} hash_of_the_marker=${{ hashFiles('m-*-a1') }}\"",
                  "ls -lan | sed 's/^/  /'"]),
        restore_step(v),
    ]))
    # 03: chain alpha again
    j.append(job(v, "03-a2", "02-a1", [chain_step(v, "alpha"), probe_step("same-chain", [marker("")]), restore_step(v)]))
    # 04: chain beta
    j.append(job(v, "04-b1", "03-a2", [chain_step(v, "beta"), probe_step("other-chain", [marker("")]), restore_step(v)]))
    # 05: no chain
    j.append(job(v, "05-n1", "04-b1", [probe_step("no-chain", [marker("")])]))
    # 06: chain alpha, after the other jobs
    j.append(job(v, "06-a3", "05-n1", [chain_step(v, "alpha"),
                                         probe_step("same-chain-later", ['git status --short | head -8 | sed "s/^/  git: /"', marker("")]),
                                         restore_step(v)]))
    # 07: chain alpha, cancelled by the time limit after its first step
    j.append(job(v, "07-c1", "06-a3", [
        chain_step(v, "alpha"),
        probe_step("before-the-cancel", [marker("")]),
        run_step("sleep until the time limit cancels the job", ["sleep 900"]),
        run_step("a step with always()", ['echo "RESULT job=$GITHUB_JOB tag=always-step ran after the cancel"'], extra="        if: always()\n"),
        restore_step(v),
    ], timeout=1))
    j.append(job(v, "08-n2", "07-c1", [probe_step("no-chain-after-a-cancelled-job", [marker("")])]))
    # 09: chain alpha, the process of the runner application that runs the job is killed after the first step
    j.append(job(v, "09-d1", "08-n2", [
        chain_step(v, "alpha"),
        probe_step("before-the-kill", [marker("")]),
        run_step("kill the process that runs this job", [
            'p=$$; c=""',
            'while [ "$p" -gt 1 ]; do c=$(cat /proc/$p/comm 2>/dev/null); [ "$c" = "Runner.Worker" ] && break; p=$(ps -o ppid= -p "$p" | tr -d " "); done',
            'echo "RESULT job=$GITHUB_JOB tag=kill process=$c pid=$p"',
            '[ "$c" = "Runner.Worker" ] && kill -KILL "$p"',
            'sleep 120',
        ]),
        run_step("a step with always()", ['echo "RESULT job=$GITHUB_JOB tag=always-step ran after the kill"'], extra="        if: always()\n"),
        restore_step(v),
    ], timeout=4))
    j.append(job(v, "10-n3", "09-d1", [probe_step("no-chain-after-a-killed-job", [marker("")])]))
    # 11: a job that runs wholly inside a container, chain gamma
    j.append(job(v, "11-k1", "10-n3", [
        probe_step("container-at-the-start", ['echo "RESULT job=$GITHUB_JOB RUNNER_TOOL_CACHE=$RUNNER_TOOL_CACHE RUNNER_WORKSPACE=$RUNNER_WORKSPACE"']),
        run_step("try the command of the runner by its name", PROBE + [
            'planning-09-chain gamma && echo "RESULT job=$GITHUB_JOB tag=command-by-name worked" || echo "RESULT job=$GITHUB_JOB tag=command-by-name failed with $?"',
            "probe after-command-by-name"]),
        run_step("try the command of the runner through the tool folder", PROBE + [
            'ls -la "$RUNNER_TOOL_CACHE" 2>&1 | sed "s/^/  /"',
            '"$RUNNER_TOOL_CACHE/planning-09-chain" gamma && echo "RESULT job=$GITHUB_JOB tag=command-in-tool-folder worked" || echo "RESULT job=$GITHUB_JOB tag=command-in-tool-folder failed with $?"',
            "probe after-command-in-tool-folder"]),
        run_step("name the chain gamma (the step does everything)", ["sh -s gamma <<'PLANNING09'"] + body("chain") + ["PLANNING09"]),
        probe_step("container-after-the-change", [marker(""), "ls -lan .. | sed 's/^/  /'"]),
        restore_step(v),
    ], container=True))
    # 12: a job without a container names the chain that the container job used
    j.append(job(v, "12-k2", "11-k1", [chain_step(v, "gamma"),
                                         probe_step("chain-of-the-container-job", ["ls -lan | sed 's/^/  /'", marker("")]),
                                         restore_step(v)]))
    j.append(job(v, "13-n4", "12-k2", [probe_step("no-chain-after-the-container-jobs", [marker("")])]))
    # 14: the internal command that sets the path of the repository, printed by a step
    j.append(job(v, "14-p1", "13-n4", [
        run_step("print the internal command in both forms", [
            'mkdir -p "$RUNNER_WORKSPACE/alt"',
            'echo "::internal-set-repo-path repoFullName=$GITHUB_REPOSITORY,workspaceRepo=true::$RUNNER_WORKSPACE/alt"',
            'echo "##[internal-set-repo-path repoFullName=$GITHUB_REPOSITORY;workspaceRepo=true]$RUNNER_WORKSPACE/alt"',
        ]),
        probe_step("after-the-internal-command", ['echo "RESULT job=$GITHUB_JOB github.workspace=${{ github.workspace }}"']),
    ]))
    # 15: no chain, with the checkout action: the control for the credential line of job 02
    j.append(job(v, "15-g1", "14-p1", [
        f"      - name: the checkout action\n        uses: {CHECKOUT}\n",
        probe_step("no-chain-with-checkout", [CREDENTIAL]),
    ]))
    return "".join(j[:count])


head = f"""# Written by planning-09/gen.py. Test of planning piece 09: a job names its chain in its first step.
name: planning-09-chain
on:
  push:
    branches: [{BRANCH}]
    paths:
      - .github/workflows/planning-09-chain.yml
      - planning-09/trigger/chain
permissions:
  contents: read
jobs:
  host:
    runs-on: ubuntu-24.04
    timeout-minutes: 45
    env:
      RUNNER_LABEL_NAME: ubuntu-24.04
    steps:
      - name: fetch
        run: |
          git clone --depth 1 --branch {BRANCH} "https://github.com/${{{{ github.repository }}}}" src
          git -C src log -1 --format='fetched commit %H'
      - name: run
        env:
          APP_KEY: ${{{{ secrets.RUNNERS_APP_PRIVATE_KEY }}}}
        run: |
          bash src/planning-09/host.sh "${{{{ github.run_id }}}}" 2100
"""
out = head + "".join(jobs_for(v) for v in ("w", "wr", "r")) + "".join(jobs_for(v, 8) for v in ("sw", "sr"))
(here.parent / ".github" / "workflows" / "planning-09-chain.yml").write_text(out)
print("written", len(out.splitlines()), "lines")
