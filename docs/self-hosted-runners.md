# Self-hosted runners for Mergepace's own CI

Maintainer notes. Mergepace's own `ci` workflow runs on two self-hosted
runners, each in its own Linux VM, instead of GitHub's paid runners.

| Label | Runs | Why separate |
|---|---|---|
| `mergepace` | pull requests | Pull request code (tests, new dependencies' `init`) runs here. The VM keeps state between jobs, so a pull request could leave things behind. |
| `mergepace-main` | pushes to `main` only | The deploy workflow ships `main` when its six `test (...)` jobs pass, so that result must come from a machine pull request code never touched. |

The `main` runner also checks every job before it starts (a job-started hook,
below) and refuses anything that isn't a push to `main` of this repository. A
pull request can change `runs-on` in its own copy of `ci.yml`; the hook is on
the runner, so it can't change that.

## If a runner is down

Jobs wait in the queue while a VM is off. To use GitHub's runners instead, set
the repository variable `CI_RUNS_ON` to `"ubuntu-latest"`, **with the quotes**
(the workflow reads it with `fromJSON`; without quotes every run fails). Delete
the variable to go back.

`CI_RUNS_ON` takes any runner label, so a managed runner service works too,
for example `"ubicloud-standard-2"` once the Ubicloud GitHub App is installed on
the organization. Each job then gets a fresh VM, so the `main`-only rule above
isn't needed there.

Set `CI_RUNS_ON` before the repository goes public, and never let outside pull
requests run on these machines.

### Jobs stay queued, or fail at "Initialize containers"

Seen on 2026-11-06: the Mac's disk filled up, the pull request VM's disk went
read-only, and after the VM restarted a newer AppArmor stopped Postgres from
starting. Check, in this order (`runner` is the pull request VM, `runner-main`
the other):

1. **Free space on the Mac** (the VMs' disks are files in `~/.lima` that
   grow as they write). Keep at least 20 GB free:

   ```sh
   df -h /System/Volumes/Data
   ```

2. **The VM's disk is writable** (`rw`, not `ro`). If it's `ro`, free space on
   the Mac first, then `limactl stop runner && limactl start runner`:

   ```sh
   limactl shell runner bash -c "mount | grep ' / '"
   ```

3. **Docker can start Postgres.** It should print "database system is ready
   to accept connections":

   ```sh
   limactl shell runner sudo bash -c 'docker run -d --name pgtest -e POSTGRES_PASSWORD=test postgres:17; sleep 10; docker logs pgtest 2>&1 | tail -3; docker rm -f pgtest'
   ```

   If it prints nothing and `sudo dmesg` shows `apparmor="DENIED" … comm="gosu"`,
   newer AppArmor is blocking the image's privilege drop. Turn that
   restriction off (step 5 of the setup does it on new VMs):

   ```sh
   limactl shell runner sudo bash -c 'sysctl -w kernel.apparmor_restrict_unprivileged_unconfined=0 && echo kernel.apparmor_restrict_unprivileged_unconfined=0 > /etc/sysctl.d/99-docker-apparmor.conf && systemctl restart docker'
   ```

   If Docker still misbehaves after a crash, reset its storage (it only holds
   images and caches):

   ```sh
   limactl shell runner sudo bash -c 'systemctl stop docker docker.socket containerd; rm -rf /var/lib/docker /var/lib/containerd; systemctl start containerd docker'
   ```

4. **The runner listens for jobs** (`active (running)`, "Listening for Jobs"):

   ```sh
   limactl shell runner sudo bash -c 'cd /home/runner/actions-runner && ./svc.sh status'
   ```

   Jobs queued while an old session was still registered may stay queued after
   the runner is back: cancel and re-run them.

## Keeping minutes down

`ci.yml` and `deploy.yml` avoid work that adds nothing:
- **Pull requests run `-race` only on what they change** (#3758): every
  changed package except `internal/web`, which only main runs with `-race`
  (rebuilding it with `-race` took ~2.6 minutes of each pull request run).
  Main runs everything with `-race` on every merge.
- **Pull requests reuse Go's test cache**: a package whose inputs haven't
  changed on that runner shows `(cached)`. Each runner's test database has a
  port taken from the runner's name, so its URL (part of the cache key) stays
  the same between runs.
- **Fresh VMs restore the Go cache** (only when `CI_RUNS_ON` is set). Its key
  changes daily, so the first run each day saves a fresh build cache.
- **A new push stops the older run** of the same pull request
  (`concurrency` with `cancel-in-progress`), and the pace gate skips a commit
  that already has a newer one. Main's runs are never cancelled.
- **Deploys skip merges that change nothing the server is built from**
  (tests, `testdata`, `docs/design/`, `site/`, `.github/`, Markdown in `docs/`
  except `docs/guide/`, and the top-level `README.md`, `AGENTS.md` and
  `SECURITY.md`), compared with the commit the server reports as running.
  Renamed files count under both names; anything unsure deploys.

## Where deploys run

`deploy.yml` doesn't use these runners: it runs on GitHub's runners, which
use Actions minutes (about 70 deploys a day, each billed as at least a minute).
To run it elsewhere, set the repository variable `DEPLOY_RUNS_ON` the same way,
with the quotes, for example `"ubicloud-standard-2"`. The runner then holds the
Google sign-in for deploys while the job runs, so only use one you trust. Delete the
variable to go back to GitHub's runners.

To deploy from the main VM, set it to `["self-hosted", "mergepace-main"]`. That
VM needs `gh` and `curl` (the deploy uses both) and the hook below that lets
the `deploy` workflow through. The image is always built for `linux/amd64`
(Cloud Run runs nothing else); on an ARM Mac, Go cross-compiles it, so it's no
slower.

## Both VMs: no shared folders, no port forwarding, no networks

Each runner runs in its own Lima VM, and both VMs follow three rules. Pull request
code is root in its VM (the `runner` user is in the `docker` group), so assume
it can do anything the VM can.

- **No folders shared with the Mac** (`--mount-none`, or `.mounts = []`). Lima
  mounts your home folder by default. It holds `~/.lima/_config/user`, the SSH
  key every Lima VM accepts, plus any tokens you keep there.
- **No port forwarding.** Lima forwards guest ports to the Mac's loopback by
  default, and a VM reaches the Mac's loopback at `host.lima.internal`. With
  forwarding on, the pull request VM could reach the main VM's test database
  during a main run. The ignore rules go first because the first matching rule
  wins.
- **No `networks:` entries** (vzNAT, `lima:shared` or bridged). Each puts the
  VM on a network that other machines share, so the pull request VM could reach
  the main VM's Postgres directly. Lima's default config may add one; remove it
  with `.networks = []`.

Lima always forwards each VM's SSH port to the Mac's loopback, and that can't
be turned off. That's safe only while the Lima key stays out of reach of the
pull request VM, which is why no folders are shared.

To apply all three rules to an existing VM:

```sh
limactl stop VM
limactl edit VM --tty=false --set '.mounts = [] | .networks = [] | .portForwards = [{"guestIP":"0.0.0.0","guestPortRange":[1,65535],"proto":"any","ignore":true},{"guestIP":"127.0.0.1","guestPortRange":[1,65535],"proto":"any","ignore":true}] + (.portForwards // [])'
limactl start VM
```

Check each VM:

```sh
limactl shell VM findmnt -t virtiofs,9p,fuse.sshfs   # must print nothing
limactl shell VM ls /Users                            # must fail
grep -E '^networks:' ~/.lima/VM/lima.yaml            # must print only "networks: []", or nothing
limactl shell VM python3 -m http.server 15432 --bind 0.0.0.0 &
sleep 3; nc -z -w 2 127.0.0.1 15432 && echo REACHABLE || echo blocked   # must say blocked
kill %1
limactl shell VM gcc --version                       # must print a version (go test -race needs cgo)
```

If a pull request VM has ever run jobs with your home folder mounted, replace
`~/.lima/_config/user` (stop all VMs, delete the key pair, start them again:
Lima makes a new one) and consider replacing the tokens kept in your home
folder.

## Setting up the `main` runner (Lima on a Mac)

1. Make the VM (2–4 CPUs and 4 GB are enough), then apply all three rules above:

   ```sh
   limactl create --name=runner-main --cpus=4 --memory=4 --disk=30 --mount-none --tty=false template://ubuntu-lts
   limactl edit runner-main --tty=false --set '.mounts = [] | .networks = [] | .portForwards = [{"guestIP":"0.0.0.0","guestPortRange":[1,65535],"proto":"any","ignore":true},{"guestIP":"127.0.0.1","guestPortRange":[1,65535],"proto":"any","ignore":true}] + (.portForwards // [])'
   limactl start runner-main
   limactl start-at-login runner-main
   limactl shell runner-main
   ```

2. In the VM, install Docker (the `postgres` service needs it) and a C
   compiler (`go test -race` needs cgo), and add a user:

   ```sh
   curl -fsSL https://get.docker.com | sudo sh
   sudo apt-get update && sudo apt-get install -y gcc
   sudo useradd -m -s /bin/bash runner
   sudo usermod -aG docker runner
   sudo -iu runner
   ```

3. Register the runner on **this repository only** (not the organization, so
   no other repository can send jobs to it): GitHub → the repository →
   Settings → Actions → Runners → **New self-hosted runner** → Linux, ARM64.
   Run its download commands, then configure with:

   ```sh
   ./config.sh --url https://github.com/OWNER/REPO --token <token from that page> \
     --name main-runner --labels mergepace-main --unattended
   ```

4. Add the hook that refuses everything except pushes to `main`. It runs before
   any step or service container, with the runner's own environment, so a
   workflow can't change what it sees:

   ```sh
   cat > ~/only-main.sh <<'SH'
   #!/bin/sh
   [ "$GITHUB_REPOSITORY" = "OWNER/REPO" ] && [ "$GITHUB_REF" = "refs/heads/main" ] || { echo "This runner only runs main of OWNER/REPO." >&2; exit 1; }
   # Pushes to main, and the deploy workflow, which starts when ci finishes
   # (a workflow_run event) or on its :07/:37 schedule (a schedule event).
   # Both always run the workflow file from main.
   [ "$GITHUB_EVENT_NAME" = "push" ] && exit 0
   [ "$GITHUB_EVENT_NAME" = "workflow_run" ] && [ "$GITHUB_WORKFLOW" = "deploy" ] && exit 0
   [ "$GITHUB_EVENT_NAME" = "schedule" ] && [ "$GITHUB_WORKFLOW" = "deploy" ] && exit 0
   echo "This runner only runs pushes to main of OWNER/REPO and its deploys." >&2
   exit 1
   SH
   chmod 755 ~/only-main.sh
   echo "ACTIONS_RUNNER_HOOK_JOB_STARTED=/home/runner/only-main.sh" >> /home/runner/actions-runner/.env
   exit
   ```

   The `schedule` line is only needed when the server runs without the
   database: with the database, a deploy put off by `DEPLOY_MIN_GAP_MINUTES`
   goes live on its own, without the line. If your runner has the older hook
   and the server has no database, add that line to `~/only-main.sh`; the
   runner reads the file on every job, so no restart is needed.

5. Start it as a service, clean Docker hourly when the disk fills, and let Docker run the Postgres image:

   ```sh
   sudo bash -c 'cd /home/runner/actions-runner && ./svc.sh install runner && ./svc.sh start'
   echo '20 * * * * root [ $(df --output=pcent / | tail -1 | tr -dc 0-9) -gt 60 ] && docker system prune -af --filter until=2h && docker volume prune -f; fstrim -a' | sudo tee /etc/cron.d/docker-prune
   sudo bash -c 'echo kernel.apparmor_restrict_unprivileged_unconfined=0 > /etc/sysctl.d/99-docker-apparmor.conf && sysctl --system >/dev/null && systemctl restart docker'
   ```

   The hourly job prunes Docker when the VM's disk is over 60% full (only what
   no job used in the last 2 hours) and runs `fstrim` every hour, so the space
   freed in the VM goes back to the Mac: without it the VM's disk file only
   grows. The deploy job also clears Docker's build cache before it builds when
   the disk is over 60% full, so a burst of merges can't fill the disk between
   two hourly runs. The AppArmor line keeps newer Ubuntu releases from blocking the
   Postgres image (see "Jobs stay queued, or fail at 'Initialize containers'").

6. Run the checks above for this VM. The runner should show as **Idle** on the
   Runners page.

A pull request can still send a job to `mergepace-main` by editing `runs-on`.
The hook refuses it before any step runs, but it holds the runner for a moment
and can delay a main run.

## The pull request runner

Same VM recipe (all three rules above), label `mergepace`, no hook. Register it on
this repository only, or in a runner group limited to it, so other
repositories' code never runs there.

## The nightly stress run

`.github/workflows/stress.yml` runs at 03:17 Toronto time on the pull request runner. Each night it stresses one of 7 parts (internal/web in four, internal/sim in two, the rest) at `-count=10` under `-race`, shuffled, in under an hour; the part rotates by date. A part that fails is run once more without the stress: if it passes, Mergepace files each failing test as flaky. A time-out is never filed: the job passes with a warning.

A failed scheduled run shows a red ✗ on main's latest commit in GitHub. It doesn't turn main red in Mergepace, which follows only runs started by a push to main. Start one part by hand from the Actions tab with `part` (for example `sim-2`, or `all`).

## Known limits

- Anything listening on the Mac's loopback (local servers, tools) can be
  reached from the pull request VM.
- Tests run on arm64; the deployed image may be amd64, so architecture-specific
  problems aren't caught here.
- After the Mac restarts, someone has to log in once so the VMs start.
- The VMs' disks are files on the Mac. If the Mac runs out of space, a VM's
  disk goes read-only and CI stops: keep at least 20 GB free on the Mac.
- Keep the VMs off the home network if you can (internet only).
