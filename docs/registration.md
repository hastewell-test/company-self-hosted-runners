# How the runners are registered

This page says how the runner system brings its runners to GitHub and takes them away again, and why it does it this way.

## The key stays inside

The runner system holds the private key of the GitHub App and makes short-lived tokens from it. Each token has only the one permission that registering needs, and it ends within an hour. Neither the key nor such a token reaches a runner, because a job could read everything that its runner holds.

## Each registration is for one job

Both kinds of runners are registered in the same way. GitHub gives a configuration that is good for one runner and one job, and the runner application starts with it. Nothing in the runner can register another runner with this configuration. When the job has ended, GitHub removes the registration.

The two kinds differ in what happens to their machine. The machine of an ephemeral runner is thrown away after the job. The machine of a persisted runner stays with everything on it, and is registered anew for its next job. So a persisted runner is missing on GitHub for a moment after each job. A job that asks for it in this moment waits in the queue of GitHub.

The runner application does not update itself, because GitHub turns its update off for such a registration.

## The names of the runners

The name of a runner on GitHub ends with a random part, and each registration has a new one. The name of an ephemeral runner starts with `ephemeral-`, and the name of a persisted runner starts with the name of its slot. A workflow finds a persisted runner by its label `runner:<name>`, which stays the same.

The random part lets no two runners have the same name, also when two computers offer runners at one place.

## A runner takes no new jobs

A stop waits for the running jobs, and no new job may start meanwhile. Because each registration is for one job, a runner that has a job gets no second one. The runner system then makes no new registration for it.

A runner that still waits for its job is removed. The runner system first asks GitHub whether the runner has a job. A job can still come in the moment after this answer. GitHub protects it today, because it refuses to remove a runner that has a job, but its documentation does not promise this.

Removing the labels of a runner would not be enough. A job can also ask only for a runner group, and then GitHub does not look at the labels.

A forced stop breaks the running jobs, and GitHub does not remove a runner that has a job. Such a runner is removed at the next start, or by GitHub itself when it was not connected for a day.

## After a hard stop

When the computer loses power, GitHub goes on listing the runners for a while. To find them again, the runner system keeps its own record. It writes a runner into the record before it registers it, and it waits until the disk holds the record. So a hard stop leaves no runner out.

At the next start, the runner system removes the runners of its record that are no longer alive. It removes a runner only when its name and its place are the ones of the record, and its id too when the record has one. So it never removes a runner of somebody else.

When the configuration names another place than before, the runner system leaves the runners of the old place alone. GitHub removes such a runner by itself when it was not connected for a day.

## Each persisted runner has a label of its own

A workflow can send a job to one certain persisted runner with the label `runner:<name>`. GitHub does not keep a label unique. So at the start, the runner system looks for a runner outside its record that already carries the label, and refuses to start when it finds one.

This check finds only a runner that GitHub lists at that moment. A persisted runner of another computer is not listed while that computer is off, or for the moment between two of its jobs. So give each persisted runner at one place its own name, also over several computers.
