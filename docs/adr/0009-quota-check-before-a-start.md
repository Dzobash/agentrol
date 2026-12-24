# 0009: A check that refuses starts on a low subscription

Status: Accepted (owner, 2026-12-23)

The owner approved the approach and chose what happens with old data and follow-ups. The other
details were left to the coordinator.

## Context

On 2026-12-23 a coordinator saw that Codex was below the limit and still sent a new PR task to an
existing Codex thread. It told itself that this was not a "launch". The rule was already written
down, so more text alone does not prevent it.

## Decision

- **A check runs before the tool call and refuses the start.** Agent tools call this a hook. The
  decision is part of `t3-quota-mcp` (`--start-check`), so the limits stay in one place.
- **It finds the subscription of an existing thread** in T3 Code's own database, which the tool
  already reads. If the subscription is unknown, the start is refused.
- **It is set up in each project,** with one entry per agent tool. The [overview](../../.agents/hooks/README.md)
  lists them, and what has been seen to work.
- **`make copy` brings it to other projects.** The script is a shared file. In the settings files
  only an unchanged earlier entry of the check is replaced. If the project changed that entry, the
  copy stops. The project's other settings stay.
- **A follow-up on a low subscription** goes to another subscription. Only if Claude, Codex, and
  both Antigravity pools cannot start either, a message that begins with `FOLLOW-UP:` goes
  through. It is logged, and shown where the agent tool has a field for that. The small plans do not
  count here, because they may not lead or review, and Mistral never reports quota.
- **A message with only the word `STOP` always goes through.** Anything else in it could be a new
  task, so then the normal rule counts. Running work is never touched.
- **Missing data, or data older than 60 minutes, refuses the start.** Only one fixed tiny task in 10
  minutes may go through, because the owner's experience is that using a subscription refreshes its
  data. This has not been tested yet. Each Antigravity pool counts on its own. Mistral is always allowed.
- **A start on another machine is refused,** because its quota cannot be read from here.
- **The check reads the quota again every time** instead of reusing the result of the last minute.
- **The check does not enforce a small model for the tiny task.** The rule asks for one. A list of
  model names in the tool would go out of date and then block every refresh, while a larger model
  costs one short answer.
- **If the check itself fails or takes too long, the start is refused.** For Grok this includes every
  call inside its wrapper, even `STOP`, because its form is not documented and cannot be read safely
  without the quota tool.

## Other options

- **The owner adds it once to their personal settings:** one place for all projects, and Codex needs
  only one approval. But it is not versioned or reviewed, and agents may not maintain it. Switching
  later is easy, because the script stays the same.
- **Only clearer rules:** nothing to maintain, but this is what failed.
- **Let the agent state whether something is new work:** simpler, but it repeats the mistake. The
  coordinator would have called it a follow-up in good faith.

## Consequences

- Every computer needs the current quota tool. After an update of the check it must be installed
  again, or all starts are refused.
- T3 Code and the agent tools can rename their tools or change their data. A new way to start work
  is not covered until someone adds it. The first live test already found one: T3 Code gives some
  agents a wrapper named `tool_call`. The lists for Gemini and Codex come from asking both agents
  for their own tools, and the names that Codex gives to hooks come from its source code.
- Codex and Mistral Vibe skip the check without a warning in T3 Code until the owner has trusted it.
  In a worktree, Codex reads the settings from the main project folder, so a change to them counts
  only after the merge. Vibe must also trust the folder of the worktrees. On 2026-12-24 the check
  refused a call from a worktree in both tools. It was a message to a made-up thread, refused because
  its subscription was unknown. A real low quota was not tested there.
- Agent tools read each other's settings. Grok loads the Claude entry too, and it is not documented
  whether it passes on `args`. Without them, the first version of that entry was a bare `sh`, which would have run
  the text of a task as commands. This was found on 2026-12-24 and never seen to happen. Since then
  every entry is one complete command, and a test checks that.
- An agent can still write a false `FOLLOW-UP:` line, but only when no other subscription is free,
  and the owner can see it in the log.
- A message to an agent counts as a start even if it is only a report, because the check cannot tell
  them apart. Only a Claude sub-agent's message to its main conversation is recognised. Work never
  stops because of this: the text goes into the final report.
- The check cannot see a new task that an agent does itself, a scheduled task when it fires, or an
  agent started with a shell command.
