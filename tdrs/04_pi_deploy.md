# Wind Tool — Putting Binaries and SQLite on the Pi

*Internal notes: decisions taken on the first concrete deploy path — crossbuild,
the copy task, the on-device directory layout, and what has to be installed on
the Pi itself. Recording this now because it starts the smoke-test of the
migration path (tdrs/03) weeks before the API exists to deploy.*
*Date: 2026-11-07*

---

## 1. Decision

**Deployed artifacts are statically linked linux/arm64 Go binaries, copied by
`task pi-copy` (scp over an ssh alias) into `~/windigo/bin` on the Pi, with the
SQLite file under `~/windigo/data`. The Pi needs no installed runtime for the
binaries — the driver is pure Go — and `sqlite3` from apt is wanted only for
on-device inspection.**

The concrete commitments:

- **`task crossbuild` exists now, ahead of the scraper/API.** tdrs/02 §4 sketched
  it as "a smoke-build before every deploy"; the migration smoke test on the Pi
  is exactly that shape of event, so the target graduates from sketch now, even
  though the only binary to build is the `cmd/migrate` stand-in. It builds
  `GOOS=linux GOARCH=arm64 CGO_ENABLED=0` into `bin/`. `bin/` is generated,
  git-ignored output like `data/`.
- **`task pi-copy` is a copy, not a deploy.** It scp's `bin/*` to
  `$(PI_HOST):~/windigo/bin/` and errors helpfully when `PI_HOST` is unset or
  unreachable references nothing. It does not restart services, stagger, or
  migrate — tdrs/03's deploy convention (scp, restart API, restart scraper) is
  still hand-staggered; this task only un-duplicates the scp typing.
- **On-device layout is one directory per user:**
  ```
  ~/windigo/bin/       migrate (later: scraper, api)
  ~/windigo/data/      windigo.db + WAL/SHM companions
  ```
  Binaries and DB live under one roof because the whole project is "static
  binaries + a plain file" (tdrs/02 §3); there is nothing worth splitting across
  the filesystem hierarchy, and `sudo` is not needed for any of it.
- **The DB file is named `windigo.db` on the device, not `dev.db`.** Prod never
  re-creates (tdrs/03 §1) — a name that advertises a destructive-rebuild path in
  dev ('dev.db') would be a standing invitation to `rm` real history. The
  `migrate` binary already takes `-db`, so the smoke test passes the name
  explicitly; later, the API's config/flags carry the same path.
- **What the Pi needs installed, and why:**
  1. **Nothing for the binaries.** `modernc.org/sqlite` (tdrs/03 §1) compiles
     the whole SQLite engine into the binary; CGO is off. `ldd`-style runtime
     deps are the glibc the 64-bit OS already ships — nothing to apt-get.
  2. **`sqlite3` for inspection, optional but expected:**
     `sudo apt install sqlite3`. The daily dev loop inspects the DB via
     `task db` (tdrs/02 §4); without the CLI, a smoke test on the Pi is only
     verifiable through Go code, which is exactly the second copy of judgment
     tdrs/02 exists to avoid.
  3. **64-bit Raspberry Pi OS.** Zero 2 W's Cortex-A53 is aarch64-capable and
     `TARGETS=arm64` builds only link against a 64-bit userspace; a 32-bit OS
     image on this model fails at exec, not subtly later (§6 risk 2).

## 2. Options considered

| | A: ad-hoc shell one-liners | B: `task crossbuild` + `task pi-copy` | C: `rsync`/fingerprint deploy script |
|---|---|---|---|
| Repeatability | none — each ssh from memory | one task per step, `--dry-run`-free inspectable | full |
| Cost | zero | ~15 lines of Taskfile | a script to own and update as binaries appear |
| Mindset fit | memory is the schema | Taskfile is the entrypoint (tdrs/02 §1) | premature — two binaries today, three someday |

**Why B won.** The Taskfile already is the executable documentation of the
topology; the copy task is the smallest unit that still leaves deploy ordering
hand-staggered (per tdrs/03 §5's deferral). A dedicated script (C) would need
migration-awareness logic beyond what smoke testing needs — and its novelty buys
nothing over an scp while scraper/API don't exist. Ad-hoc (A) fails the
repeatability bar this whole repo was set up to enforce.

## 3. Why record it separately (not an update under tdrs/03)

tdrs/03 §3 said "no cross-compiled migration CLI" — in context, that meant no
migration CLI *created for prod deploy*, on the reasoning that the API is the
single migrator. That reasoning still holds; `cmd/migrate` is the dev/Taskfile
stand-in that copies the API's one code path, and crossbuilding it for a smoke
test is a dev artifact, not a prod component. Putting those two sentences in
adjacent paragraphs without a boundary note invites later confusion, so this
record draws the boundary: **the API remains the only prod migrator;
crossbuild/pi-copy exist for smoke-testing the shared code path.**

## 4. The smoke test the tasks enable

The first point where this repo's decisions meet real hardware:

```sh
task crossbuild && task pi-copy
ssh $(PI_HOST) 'cd ~/windigo && ./bin/migrate -db data/windigo.db'
ssh $(PI_HOST) 'cd ~/windigo && sqlite3 data/windigo.db ".schema" && \
  sqlite3 data/windigo.db "PRAGMA journal_mode" && \
  sqlite3 data/windigo.db "SELECT * FROM goose_db_version"'
```

Assertions worth having (all already covered by Go tests against the shared
package — this exercise confirms the *device*, not the SQL): `stations` exists,
`observations` deliberately absent (tdrs/03 update note), `journal_mode` →
`wal`, goose's version table at 1.

## 5. Deliberately deferred

- **`task deploy`** (scp + restart + stagger in one target) — tdrs/03 §5 stands
  until the API exists and "becomes ceremony".
- **Pre-migration `VACUUM INTO` automation** — tdrs/03 §4 already declares it a
  manual pre-restart step; automating it with the deploy is part of that same
  deferral.
- **`rsync` over scp, systemd units, a service user** — none add value while
  artifact size is tiny and there is nothing to restart.
- **32-bit OS image support** — rejected in §1.3 by exec-failure, not by a
  build target.

## 6. Known risks (in order of what will bite)

1. **`PI_HOST` naming and staleness.** An ssh-config alias (e.g. `windigo-pi`)
   beats `user@ip` because the IP changes with DHCP. The task documents this
   expectation in its `desc`.
2. **32-bit OS image burned onto the Zero 2 W** — the smoke test surfaces it
   immediately (`exec format error`), so the cost is one confused minute, not a
   deploy-gate failure later. Verify with `uname -m` → `aarch64` on first run.
3. **SD card endurance conveniently invisible at smoke-test scale.** One
   migration is a rounding error; the card concern (tdrs/01 §4) applies to the
   eventual real deployment, so do not read a green smoke test as a note about
   durability.
4. **`~/windigo` outliving a failed smoke test.** The data dir might quietly
   survive user-forgotten state (an old `windigo.db` from earlier testing);
   the smoke test's `-db data/windigo.db` must either start absent or be
   honestly reset (`rm -f windigo.db{,-wal,-shm}`) — never assume.

---

*"This record partially activates tdrs/03 §5's `task deploy` deferral — that
item is scoped down to 'rest of the deploy path that needs services to exist';
the scp/copy half is now tdrs/04 §1."*
