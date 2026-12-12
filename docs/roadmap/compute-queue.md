# Milestone 5: Compute queue

**Status:** planned · **Depends on:** [load balancer](load-balancer.md)
(WireGuard network, scheduler, intermittent nodes),
[blob storage](blob-storage.md) (inputs and outputs)

Replicas serve requests. A compute queue runs **jobs**: work with a start
and an end, such as video encoding, builds, test runs, data imports, AI
inference or nightly reports. Docktrine places each job on a node with room,
anywhere on the private network, and runs it again somewhere else if that
node goes away. Spare machines, like a desktop at home, become useful
capacity, because a job that's interrupted just runs again.

## Why

- **Background work has no home today.** Apps run their own workers and
  cron containers, sized for the peak and idle the rest of the time, on one
  node.
- **Spare compute is wasted.** A desktop with a GPU, or a node that's quiet
  at night, could take work but can't hold an app that has to stay up.
- **It reuses what milestone 1 builds.** The scheduler, the WireGuard
  network, node labels and intermittent nodes are all there already.
  Milestone 3 adds somewhere to put inputs and outputs.

## Goals

- **Jobs as a resource.** A job is a container image and a command, with:
  - resources (CPU, memory, GPU), and node labels it needs or prefers
    (`gpu`, `arch=arm64`, `not intermittent`);
  - a timeout, a retry count and a priority;
  - environment variables and secrets, like an environment;
  - inputs and outputs in blob storage, or on a volume.
- **Runs anywhere on the network**, including intermittent nodes, and is
  requeued when its node disappears.
- **Several ways to submit work:**
  - the UI, CLI, API or MCP: `docktrine jobs run <image> -- <cmd>`;
  - from an app, with a key scoped to its own queue, so Docktrine becomes
    the app's background job runner;
  - fan-out: one submission makes N tasks (`--parallel 20` over a list of
    inputs), with a parent job that shows progress across them;
  - on a schedule, replacing hand-made cron containers;
  - named jobs in `docktrine.yaml`, deployed with the app and run by name.
- **Fair use of nodes.** Concurrency limits per queue and per node. Apps
  serving traffic always come first on a shared node.
- **Visibility.** A **Jobs** page with the queue, running and finished
  jobs, logs, retries, and use per node. Each node shows the jobs it's
  running.

## Non-goals (for now)

- A framework for splitting one computation across machines (MPI, Ray,
  Spark). Those can be deployed as stacks, and the queue can start them.
- Exactly-once processing. Jobs run at least once.
- Long-running services as jobs. Those are environments with replicas.

## How it fits

- A job runs over Docker on the node, like a deploy, so nodes need no
  agent.
- It uses the same node selection as replicas, with the same labels and
  resources that preflight checks already read.
- Secrets, the audit log, roles and MCP work as they do for apps.
- Jobs can write their output to blob storage, and a static site can serve
  it (reports, build artifacts).

## Design sketch

- **Queue in Docktrine's database.** The scheduler takes jobs by priority,
  places each on a node that has free resources and matches its labels,
  and starts its container.
- **Watching.** Docktrine follows the container, keeps the logs and the exit
  code, and removes the container when the job ends.
- **Failure.** If the node sleeps, goes offline or stops answering, the job
  goes back in the queue and runs on another node. Jobs should be safe to
  run twice. They can save checkpoints to their output to resume where they
  left off.
- **MCP.** Tools `list_jobs`, `get_job`, `get_job_logs`, `run_job`,
  `cancel_job` and `retry_job`. `run_job` is limited per key (jobs at
  once, and per day), so an assistant in a loop can't fill the queue. The
  Claude skill gets a playbook: write the job, test one task, then fan out.

## Phases

1. One-off jobs from the UI, CLI, API and MCP, with placement, logs,
   timeouts and retries.
2. Requeue on node loss, intermittent nodes, and limits per queue and node.
3. Fan-out, schedules, and jobs in `docktrine.yaml`.
4. App-submitted jobs, inputs and outputs in blob storage, and GPUs.

## Open questions

- Do some uses need exactly-once behaviour, or is at-least-once with
  checkpoints enough?
- How is a GPU shared between jobs: one job per GPU, or time-sliced?
- Do jobs pull their image from the built-in registry close to the node, or
  is a cache per node needed for big images?
- Should apps reach the queue through Docktrine's API, or a lighter
  endpoint that's safe to expose to them?
