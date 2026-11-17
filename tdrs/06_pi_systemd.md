# Wind Tool — Running the Services on the Pi (systemd)

*Internal notes: decisions taken on how the API (and later the scraper) run on
the device: supervision, boot persistence, logs, and what a deploy actually
types. Recording this because "binary in a terminal session" was fine for the
smoke test but doesn't survive logout, reboot, or a crash.*
*Date: 2026-11-17*

---

## 1. Decision

**Each long-running binary gets one systemd *user* unit, checked into the repo
under `deploy/systemd/` and installed onto the device by a one-time
`task pi-install` (units into `~/.config/systemd/user/`, lingering enabled so
the user manager starts at boot). A deploy is one command: `task pi-deploy` —
crossbuild, copy, and the staggered restarts in one explicit command list;
tdrs/03 §1's API-first/scraper-after ordering moves from memory into the
target's command order.**

The concrete commitments:

- **One unit per binary, no ordering between units.** `windigo-api.service`
  now, `windigo-scraper.service` when the scraper exists. tdrs/03 §1 already
  rejected unit-ordering machinery — the units don't encode the stagger; the
  deploy target does (§3).
- **User units, not system units.** Keeps tdrs/04's no-sudo layout intact:
  unit files are user files, `systemctl --user restart` needs no sudo. The
  one-time cost is `sudo loginctl enable-linger $USER` — sudo once, at
  install, same class as `apt install sqlite3`.
- **Unit shape is boring:**
  ```ini
  [Unit]
  Description=windigo API
  # no network deps: binds a local port, owns a local file

  [Service]
  WorkingDirectory=%h/windigo
  ExecStart=%h/windigo/bin/api -db data/windigo.db
  Restart=on-failure
  RestartSec=10

  [Install]
  WantedBy=default.target
  ```
  `-db data/windigo.db` is explicit (tdrs/04: nothing on the device may use
  the `dev.db` default). SIGTERM is systemd's default kill signal, which is
  exactly what `cmd/api`'s graceful `Shutdown` traps (tdrs/05 §1) — a restart
  drains, then the new binary migrates-at-open or exits nonzero (tdrs/03 §1).
- **Fail-fast becomes a slow retry loop, by design.** A migration failure
  exits nonzero, systemd restarts after 10s, forever until fixed. That is
  tdrs/03 §6.1's "one failed unit restart cycle" generalized — loud in
  `journalctl`, safe by construction.
- **Logs are journald, nothing else.** Go logs to stderr; user-unit stderr
  lands in the journal. `journalctl --user -u windigo-api -f`. No log files,
  no rotation config; journald caps itself.
- **Health endpoints stay human-facing.** `/v1/health/live` and `/ready` are
  for `curl` and scripts; they are *not* wired to systemd (no sd_notify, no
  watchdog). A probe that restarts on a slow DB ping is machinery the deploy
  doesn't need yet.

## 2. Options considered

| | A: nohup/tmux (status quo) | B: systemd user units + linger | C: system units (`User=pi` in /etc) |
|---|---|---|---|
| Survives logout/reboot | no / reboot only | **yes** | yes |
| Restart on crash | none | **yes, with back-off** | yes |
| Logs | terminal scrollback | **journald** | journald |
| sudo per operation | n/a | **none** (one-time linger) | every install *and* restart |
| Root-owned files | none | **none** | unit files in /etc |
| Quirks | process dies with the shell | `systemctl --user` over ssh needs the user manager up | needs a service-user decision tdrs/04 §5 deferred |

**Why B.** A keeps the current failure modes (dead after logout, no restart,
no logs). C is the dead-standard choice and has no bus quirks, but it
re-introduces sudo into the daily deploy loop and forces the service-user
question that has had no reason to exist. B matches the existing layout; its
only real quirk — ssh sessions must find the user manager — is solved by the
same one-time linger step that makes the unit start at boot.

## 3. Install (one-time target) and deploy (every time)

Install is a task target, not a remembered command line — tdrs/02 §1's rule
has no one-time exemption:

```yaml
pi-install: # one-time (and idempotent) systemd user-unit install on the device
  cmds:
    - ssh "$PI_HOST" 'mkdir -p ~/.config/systemd/user'
    - scp deploy/systemd/*.service "$PI_HOST:.config/systemd/user/"
    - ssh "$PI_HOST" 'systemctl --user daemon-reload && systemctl --user enable --now windigo-api'
    - ssh "$PI_HOST" 'sudo loginctl enable-linger "$USER"'
  preconditions:
    - sh: test -n "$PI_HOST"   # same precondition contract as pi-copy (tdrs/04)
```

- **Idempotent, not destructive**: re-running after editing a unit file in the
  repo is the natural "update the units" path — `daemon-reload` re-reads,
  `enable --now` no-ops when already enabled, re-granting linger is harmless.
  The only sudo is the linger line, which asks for the device password once.
- **Unit changes are still not deploys.** A new binary is `crossbuild` +
  `pi-copy` + restart; a changed unit file is `pi-install` (which reloads but
  deliberately does not restart a running service — add a restart if the unit
  change demands it).

Deploy is the target the earlier records sketched — tdrs/03 §5 called it
`task deploy`; the `pi-` prefix keeps the on-device family (`pi-copy`,
`pi-install`, `pi-deploy`) greppable, and that is the only deviation:

> **Update (2026-11-17, pre-implementation):** the family ships as `pi:copy`,
> `pi:install`, `pi:deploy` — a `pi:` colon prefix instead of `pi-`, same
> greppability, and the colon reads as a namespace rather than a hyphenated
> compound. tdrs/04's `pi-copy` mentions refer to this target under its old
> name. The linger line runs `ssh -t` — hit on the first real run: sudo over a
> non-interactive ssh has no tty to read the password from. The target
> definitions below are otherwise as written.

```yaml
pi-deploy: # new binaries onto the device, restarted in the tdrs/03 order
  cmds:
    - task: crossbuild
    - task: pi-copy
    - ssh "$PI_HOST" 'systemctl --user restart windigo-api'
    # scraper, when it exists: its restart line goes here, after the API's
```

- **The stagger is the command order, visible in the Taskfile.** tdrs/03 §1's
  objection was to unit-ordering machinery and oneshot services arbitrating
  the sequence, not to writing the order down; a target whose commands read
  top-to-bottom in deploy order is executable documentation, and it makes
  skipping the stagger (tdrs/03 §6.1's failure) a deliberate edit rather than
  a forgotten ssh.
- **`pi-deploy` doesn't migrate** — the API migrates at open (tdrs/03 §1);
  the restart is what triggers it. No pre-restart `VACUUM INTO` here either:
  that stays the manual pre-migration step tdrs/03 §4 declares.
- **`pi-copy` remains a copy, not a deploy (tdrs/04 §1) and stays
  independently runnable.** `pi-deploy` composes it with crossbuild and the
  restart; nothing in `pi-copy` learns about services.

Reading the service's logs means ssh + journald (§1: stderr is captured, not
written to files):

```sh
ssh "$PI_HOST" 'journalctl --user -u windigo-api -f'    # tail: follow live
ssh "$PI_HOST" 'journalctl --user -u windigo-api -n 50' # last 50 lines
ssh "$PI_HOST" 'systemctl --user status windigo-api'    # state + last lines
```

All of it is `--user` — system-unit logs would drop the flag, user-unit
logs hide without it. `-f` is the dev-loop default after a deploy; a
fail-fast restart cycle (§1) shows up as pairs of systemd start/stop lines
around the API's own error line, so the tail is the diagnosis.

## 4. Deliberately deferred

- **rsync over scp** (tdrs/04 §5's other half) — stays deferred;
  fingerprint-based sync buys nothing at artifact sizes here.
- **Conditional / health-gated deploys** — `pi-deploy` copies and restarts
  unconditionally; "restart only if the binary changed" or "verify `ready`
  after restart" is machinery until deploys become frequent enough to annoy.
- **`Restart=always` vs `on-failure` refinement, `TimeoutStopSec` tuning** —
  defaults first; change only when observed behaviour asks.
- **sd_notify / `WatchdogSec`** — would put health knowledge inside the
  binary's runtime; revisit if a hang mode ever appears (currently the API
  either serves or exits).
- **Network deps on the scraper unit** (`After=network-online.target`) —
  lands with the scraper's unit file, which is also when jitter/back-off
  behaviour can be observed under restarts.

## 5. Known risks (in order of what will bite)

1. **scp over a running binary (`ETXTBSY`)** — writing in place to a file
   Linux is currently executing fails with "text file busy", so the first
   `pi-copy` with the API up and running fails the copy. Fix in `pi-copy`:
   scp to a dot-named temp and `ssh mv` into place — a rename swaps the
   directory entry, the old inode keeps serving until the restart. Bites
   once, then never.
2. **Linger forgotten** — the unit works right after `pi-install` and
   silently doesn't start at the next reboot. The target's last command is
   the linger grant; `loginctl show-user $USER -p Linger` is the check.
3. **`systemctl --user` over ssh failing to find the bus** — same root cause
   as risk 2 (user manager not running); with linger enabled it resolves.
   If it ever bites mid-deploy, the error is immediate, not subtle.
4. **Restart loop hammering a broken migration** — 10s back-off keeps it
   polite; the DB file is local and WAL, so a retry loop costs nothing but
   noise until someone reads `journalctl`.

---

*"Activates the deferred 'systemd units' item of tdrs/04 §5 — the 'service
user' and 'rsync' halves of that line stay deferred — and tdrs/03 §5's
`task deploy` deferral, as `pi-deploy` (§3): the stagger is the target's
command order, not unit machinery. tdrs/02 §5's 'no systemd unit supervision
during dev' divergence also stands: dev keeps `task dev`."*
