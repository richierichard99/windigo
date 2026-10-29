---
name: Windigo Workflow
description: How development works in the windigo repo — TDR-first decisions, Taskfile as the single entrypoint, agent-run verification, agent never stages or commits. Use for any windigo work.
---

# Windigo Workflow

How to develop in this repository. Read `README.md`; read all `tdrs/*.md` before
proposing anything. Those records are the contract this skill describes.

## 1. TDR first, then code

- Anything non-trivial starts as a decision record in `tdrs/`, numbered
  `NN_<topic>.md`, dated, before implementation starts. Cheap decisions
  (typos, mechanical edits) don't need one.
- Match the voice of the existing records: decision first, options considered
  (the trade-off matters more than the choice), why the winner won,
  "deliberately deferred" items, and known risks in order of what bites.
- The user reviews and commits the TDR before implementation. Never write code
  for a decision that isn't recorded or clearly covered by an existing TDR —
  draft the record (or an amendment to an existing one) and wait.
- Don't silently expand something a TDR deliberately deferred. Flag it instead.

## 2. Taskfile is the single entrypoint

- Every dev operation goes through a `task` target (bootstrap, dev, test, seed,
  mock, crossbuild, clean...). Don't run ad-hoc commands the user would need
  to remember or retype; add a target with a `desc`, and document it in the
  README quickstart/assertion tables so the Taskfile stays executable
  documentation of the topology.
- `task bootstrap` is destructively idempotent. Nothing under `data/` is ever
  committed; the DB must be recreatable from nothing (`bootstrap` + `seed`).
- Toolchain pinning lives in `go.mod` (`toolchain` directive), intent lives in
  the Taskfile.

## 3. Verification: the agent runs the full loop

- After implementing, the agent runs the relevant targets itself until green —
  at minimum the `test` target, plus `bootstrap` (and later `seed`) whenever
  schema, seeding, or DB-adjacent code changed.
- Then hand back: the diff, the target names run and their outcomes, and
  anything discovered that a TDR didn't anticipate.
- Small increments. Present one reviewable unit at a time rather than dumping
  an entire component.

## 4. Git protocol: make the diff, never stage, never commit

- Make the changes, but do NOT run `git add` or `git commit`. Leave the working
  tree unstaged/untracked and stop there. Committing or staging requires an
  explicit go-ahead from the user in that moment — "unless told otherwise"
  means told by the user, per instance, not assumed from a past session.
- Then wait for the user to check and approve.

## 5. Everything tested; commits are self-contained nuggets

- Every unit of work ships with tests that pass before handoff. Code changes
  include or update `go test` coverage for the behavior; tooling and
  scaffolding are verified by the `task` target(s) that exercise them (e.g.
  `bootstrap` producing a schema-true DB). No work is handed off red.
- Structure work so each unit is a small, self-contained functional nugget:
  independently buildable and valuable, with its tests passing on its own, so
  the user can commit it as one clean commit.

## 6. Standing constraints

- Go for the scraper and API; SQLite as a plain file in WAL mode; no Docker in
  the daily loop (container = opt-in profile later, never hosting the DB).
- Schema: composite PK `(station_id, epoch)`, multi-station from day one.
  Schema changes only via the migration path/TDR, never ad-hoc.
- Any code that will touch real feeds: honest custom `User-Agent`, ≥60s
  interval with jitter, back-off on non-200s, per-station failure isolation.
  Mocks/fixtures must cover the known failure modes: normal payload,
  stale/frozen epoch, flatline, 403/bot-block.
- Commit messages: conventional `type: subject` (repo history uses `chore:`,
  `chore(tdr):`).
- Language in code, comments, TDRs, and README: lowercase-ish technical
  English like the existing docs.

## References

- `tdrs/01_architecture.md` — components, capacity, schema, real risks
- `tdrs/02_local_dev.md` — why everything is local, Taskfile targets sketch
- `README.md` — quickstart + layout
