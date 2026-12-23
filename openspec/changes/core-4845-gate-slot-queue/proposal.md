# Gate slot: a labelled first-come queue instead of handoffs by chat

Ticket: CORE-4845 (queue:core:main).

## Why

On 2026-12-19 sessions handed the Mac gate slot to each other by chat message. android#97 and
core#336 started 32 seconds apart, the slot sat idle between handoffs, and the orchestrator spent
its turns routing "GO" messages. `script/gate-slot.py` already queues callers first come, first
served, starts the next one when the holder exits and reclaims a dead holder, but a waiter shows
only a repository, head and pid, so people could not tell which PR held the slot or which came
next, and nothing tested callers that join the queue at the same moment.

## What Changes

- **`enqueue` and `status` subcommands.** `gate-slot.py enqueue [--label L] [--no-wait] -- CMD`
  and `gate-slot.py status` name the two operations. The existing `[--no-wait] -- CMD` and
  `--status` forms keep working unchanged, so no repository's gate entry changes.
- **Labels.** `--label` (or `BEAMFALL_GATE_SLOT_LABEL` when the option is absent) names the run,
  for example `core#336@6d1b8e59`. It is stored in the queue entry and shown after the pid and
  elapsed time in `status`, waiter notices and `GATE_SLOT_BUSY`, so the `pid N, <elapsed>` text
  that sibling gate tests match is unchanged. Labels are folded to one line of at most 80
  characters.
- **Concurrent enqueue is tested.** Six callers started together each get their own sequence
  number, run alone and run in sequence order.

## Non-goals

- Changing how a sibling repository's gate calls the slot. They can export
  `BEAMFALL_GATE_SLOT_LABEL` when they want a label.
- Explaining the 2026-12-19 collision. The queue was already first-come; the handoffs went around
  it, and the cause of the 32-second overlap is not established here.
