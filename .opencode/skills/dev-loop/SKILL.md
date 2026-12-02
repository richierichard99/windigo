---
name: Windigo Dev Loop
description: Orchestrated development for non-trivial windigo work — planner and architect run in the main session with human gates, then each commit-sized unit is built by a fresh implementer subagent (glm-5.3-flash) and checked against the real diff by a fresh reviewer subagent (glm-5.3) before any commit exists. Use when the user asks to run the dev loop, or wants spec → plan → implement → review orchestration.
---

# Windigo dev loop

A four-role protocol for non-trivial work. The main session is planner,
architect, and orchestrator — and the human's gate. `implementer`
(glm-5.3-flash) and `reviewer` (glm-5.3) are subagents defined in
`.opencode/agents/`; model choices live there, not here. One unit in flight
at a time; no worktrees, no parallelism.

Load the `windigo-dev` skill before phase 1 and honor it throughout — it is
the repo contract (TDRs, Taskfile entrypoint, agent-run verification, git
protocol, nugget-shaped commits).

## Session state

Create `.agent/<YYYYMMDDTHHMMSSZ>/` for this run (git-ignored scratch):

    spec.md      objectives, constraints, definition of done, validation
    plan.md      the commit-sized units, in order
    tasks/       one brief per unit (T001.md, ...)
    reviews/     one review report per unit round

Everything durable lives in these files, so a run can pause and resume, and
the human can read the trail in any editor. To resume, read the newest
session dir and continue from its plan and reviews. Trust the files over
memory.

## Commit mode — establish first, per run

Never assume this from an earlier session. At kickoff, apply whichever of
these the user granted for this run:

- **check** (the default when nothing was said): after each unit's review
  cycle, show the summary and the diff, and commit only on the user's word.
- **autonomous**: granted explicitly for this run, in this conversation. The
  orchestrator commits each reviewer-approved unit itself and reports after.

Either way the orchestrator is the only role that stages or commits, with
a conventional `type: subject` message scoped to the unit. The implementer
agent cannot stage or commit at all — that is locked in its permissions.

## Phase 1 — Planner (main session)

Interrogate the user until you can state the work back and they agree it
is right: objectives, constraints, definition of done, and how it will be
validated. Small things get agreed in chat; anything non-trivial is
written to `spec.md` and shown back in readable chunks. This is the first
human gate — do not plan past it.

## Phase 2 — Architect (main session)

Design from the spec, with the repo read first: `README.md`, the relevant
`tdrs/`, and the code the work touches. Then write `plan.md` as an ordered
list of commit-sized nuggets (T001, T002, ...), each:

- one self-contained functional unit, independently buildable and green
- the exact files it will touch
- the tests it ships with
- its verification targets (`task test` minimum; `task bootstrap` whenever
  schema, seeding, or DB-adjacent code changes)
- what it deliberately does not do (later units' work, or not at all)

If any unit hides a significant technical decision, stop: draft the TDR
(or an amendment), and wait for the user to review and commit it before any
code exists. Present the plan; the user waves it through or amends it.
This is the second human gate.

## Phase 3 — Build loop (per unit, strictly serial)

For each unit, write `tasks/T00N.md` — the brief: goal, files, tests,
verification targets, out-of-scope. Then:

1. **Implement.** Spawn a *fresh* `implementer` subagent with the brief.
   Fresh context per unit is deliberate: the brief carries the unit, not
   conversation history.
2. **Review.** Spawn a *fresh* `reviewer` subagent with the brief and the
   unit's diff — the working-tree diff since the last commit, before
   anything is staged or committed. Save the report to `reviews/`.
3. **Fix rounds.** On a `fix` verdict, send the blocking findings back to
   the *same* implementer session (continue it by sessionID) — fix rounds
   keep the unit's context; new units never do. Re-review after each round.
   After three rounds without a pass, stop and hand the unit to the user.
4. **Commit.** Review gates the commit: only after `approve` does a commit
   happen — show the summary and diff, and commit on the user's word, or
   commit and report per autonomous mode. If the user declines a commit,
   stop; never start the next unit on top of uncommitted changes.
5. **Next unit.** Never two in flight. If a unit's findings invalidate the
   plan, or anything is unclear or security-shaped, stop and ask — the
   loop does not improvise.

## Phase 4 — Hand back

Summarize the run: commits made (or the diff standing), the targets run
and their outcomes across units, review findings worth remembering, and
anything the tdrs did not anticipate. No work hands off red, and the user
always gets the last look.
