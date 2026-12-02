---
name: Windigo Workflow
description: How development works in the windigo repo — TDRs for significant decisions, Taskfile as the single entrypoint, agent-run verification (local machine only, the Pi is prod), agent never stages or commits. Use for any windigo work.
---

# Windigo Workflow

How to develop in this repository. Read `README.md`; read all `tdrs/*.md` before
proposing anything. Those records are the contract this skill describes.

## 1. TDR for significant decisions, then code

- TDRs are for significant technical decisions, not every technical
  consideration: a choice that adds a component or capability, changes the
  shape of the system, or has consequences that outlive the diff needs a
  record — e.g. introducing a GraphQL router. Routine, reversible work
  (typos, mechanical edits, changing a field to a uuid) doesn't. When a
  decision is borderline, ask the user rather than defaulting either way.
- A record lives in `tdrs/`, numbered `NN_<topic>.md`, dated, written before
  implementation starts.
- Match the voice of the existing records: decision first, options considered
  (the trade-off matters more than the choice), why the winner won,
  "deliberately deferred" items, and known risks in order of what bites.
- The user reviews and commits the TDR before implementation. Never write code
  for a significant decision that isn't recorded or clearly covered by an
  existing TDR — draft the record (or an amendment to an existing one) and
  wait.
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
- Scope: this machine only. Never ssh, scp, or otherwise connect to `$PI_HOST`
  — the Pi is prod, and everything that runs on it (smoke test included) is
  the user's to execute, per instance. The agent doesn't touch the device,
  not even read-only checks like `ssh ... ls`, unless the user asks in that
  moment. What the agent may do locally: `task crossbuild`,
  `task --dry pi-copy` (preconditions without traffic), and static checks.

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

- No TDR references in code, ever. Decision records live in `tdrs/` and are
  the contract; code and comments must stand on their own — never cite
  `tdrs/NN §X` (or any other pointer to a record) in `.go`, `.sql`, Taskfile,
  scripts, or comments of any kind. If a comment needs the reasoning, state
  the reasoning inline instead of pointing at a document. This applies even
  when a TDR phrase reads like documentation; the user hates these
  references in code, and stripping them after the fact is wasted review
  effort. (Markdown docs like README may still link records.)
- Go for the scraper and API; SQLite as a plain file in WAL mode; no Docker in
  the daily loop (container = opt-in profile later, never hosting the DB).
- Schema: composite PK `(station_id, epoch)`, multi-station from day one.
  Schema changes only via the migration path, never ad-hoc; a TDR as well
  when the change is significant.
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
- `tdrs/03_migrations.md` — one migrator, at API open; deploy stagger
- `tdrs/04_pi_deploy.md` — crossbuild/pi-copy, device layout, prod rules
- `README.md` — quickstart + layout
