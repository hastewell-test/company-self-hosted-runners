# How the runners are registered

This page says how the runner system brings its runners to GitHub and takes them away again, and why it does it this way.

## The key stays inside

The runner system holds the private key of the GitHub App and makes short-lived tokens from it. Each token has only the one permission that registering needs, and it ends within an hour. Neither the key nor such a token reaches a runner, because a job could read everything that its runner holds.

## The two kinds register in different ways

An ephemeral runner is registered just in time. GitHub gives a configuration that is good for this one runner and its one job, so nothing in the runner can register another one.

A persisted runner is registered with the configuration step of GitHub's runner application. The step leaves registration files in the runner. Because these files are kept, the runner comes back as the same runner after a stop, and it leaves no dead entry on GitHub. The step needs a registration token, which could register more runners for one hour. So the step runs before the first job, and the token must be gone by then.

In both forms, the runner application does not update itself. The runner system brings the newest version, so that no runner downloads it before a job.

## A runner takes no new jobs

A stop waits for the running jobs, and no new job may start meanwhile.

For a persisted runner, the runner system removes all of its labels on GitHub. A job finds a runner only through labels, so GitHub gives this runner no new job, and the job that it has goes on. When that job has ended, the registration can be removed.

GitHub's own default labels could not be removed if the runner application added them, because GitHub keeps those as read-only. So the runner system names them itself, like every other label, when the setting asks for them.

An ephemeral runner needs no such step, because it never takes a second job. One that still waits is removed at once. GitHub refuses to remove a runner that has a job, so a job that came in the same moment is not lost.

## After a hard stop

When the computer loses power, GitHub goes on listing the runners for a while. To find them again, the runner system keeps its own record. It writes a runner into the record before it registers it, so that no moment of a hard stop can leave a runner out.

At the next start, the runner system removes the ephemeral runners of its record that are no longer alive. It never touches a runner that is not in its record, because that runner belongs to somebody else. Persisted runners stay listed, because they come back.

## Each persisted runner has a label of its own

A workflow can send a job to one certain persisted runner with the label `runner:<name>`. GitHub does not keep a label unique. So at the start, the runner system looks for a runner outside its record that already carries the label, and refuses to start when it finds one.
