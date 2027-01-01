# How to work with the coordinator

> **TL;DR:** You talk to one agent, the coordinator. It shows you a plan, hands out the work, gets it
> checked, normally by a model from another company, and asks before it publishes anything. First
> time here? Do the [one-time setup](#one-time-setup), [start a session](#start-a-working-session),
> then copy an [example prompt](#example-prompts).

In this guide and in the rules for agents, "the owner" means you: the person who runs the agents and pays for the plans. The rules for agents are in [AGENTS.md](AGENTS.md) and [.agents/routing.md](.agents/routing.md).

agentrol spreads work evenly across your AI subscriptions and aims to keep any of them from running dry mid-day. See [README.md](README.md#why-this-project-exists) for why this project exists.

## The idea

```text
You
 └─ Coordinator     a normal T3 thread that you start and talk to
     ├─ Task lead A   sub-agent: builds, gets a review, fixes, reports once
     │   └─ Reviewer    sub-agent: checks the work, different AI maker
     └─ Task lead B   sub-agent, runs at the same time on another plan
```

You talk to **one** thread. It plans and hands out the work. Each task lead reports back once, when its task is finished, so the main thread stays small and uses less quota.

## One-time setup

Do this before your first session. Skip the lines about plans you don't have. A few lines also say what to repeat later.

- [ ] **Grok:** in Cursor, press Ctrl+Shift+J, open **General**, and turn **Privacy Mode** on (no training). Use the same account in T3 Code. Agents use Grok also in private projects, so tell them if you turn this off.
- [ ] **Mistral, training:** Mistral may train on what its models see in Vibe, also in private projects, unless you turn that off. In Mistral's Admin panel, select **Vibe** under **Manage**. Under **Privacy**, turn off **Allow your interactions to be used to train our models** ([source](https://help.mistral.ai/en/articles/455207-can-i-opt-out-of-my-input-or-output-data-being-used-for-training)). Mistral Studio and the API have their own switch.
- [ ] **Mistral, quota:** it reports no quota. Now and then, read the used percent and the reset date on Mistral's page and type `t3-quota-mcp mistral <used percent> <YYYY-MM-DD>`. Dispatch and routing use it for up to 7 days or until reset.
- [ ] **Old skills:** if you installed the [tstack](https://github.com/t3dotgg/tstack) skills for yourself before, remove those personal copies. In Claude Code a personal skill wins over the project's skill with the same name, and the `full-send` from tstack merges by itself.
- [ ] **Quota tool:** build it and add it to T3 Code as described in [its README](tools/t3-quota-mcp/README.md). Restart T3 Code after every update of the tool.
- [ ] **Quota check:** it refuses new work on a subscription that is too low, or on another plan or model than the quota tool chooses. Install the tool with `make -C tools/t3-quota-mcp install`, and again after every update. Then trust the check once in Codex, Mistral Vibe, and Grok, as [this table](.agents/hooks/README.md) shows. Codex and Grok need this in the main folder of every project. Vibe also needs `~/.t3/worktrees`, because agents often work there. Until then these three skip it.

- [ ] **Leak check:** run `make setup` and `make install-betterleaks` in this repository. Without Betterleaks every push is blocked, also the pushes of agents. Run the second command again when a push asks for it.
- [ ] **Your personal words:** list your real name, private domains, and device names in `~/.config/repository-privacy/personal-patterns.txt`, as [this example](CONTRIBUTING.md#personal-patterns) shows. Commits and pushes with one of them are then blocked, and the message never shows the word. If you already have this file for another project, it works here without a change. Write the list yourself in an editor. Agents may not open it, so never paste it into a chat.

## Start a working session

1. **Pick the plan for the coordinator.** Only Claude and Google can do this job. Ask any open thread:

   > Ask the quota tool with `choose_route` for `JOB: coordinator; risk=normal`. Which plan does it choose?

2. **Start a new thread** on that plan, with the model and effort from the table:

   | Plan | Coordinator model | Effort |
   |---|---|---|
   | Claude | Claude Opus 5.6 | `medium` |
   | Google (Antigravity) | Gemini 4 Neon | `medium` |

   Codex, Mistral, and Grok do other jobs. They cannot be coordinators.

3. **Say what you want.** You don't need to name models. The quota tool picks plan and model at every start, and [routing](.agents/routing.md#choosing-a-plan) explains how.

**Reading the pace number:** it compares the quota left with the time left in the week. It is not the same as "most quota left". `+38` means quota will be wasted, so use this plan more. `0` is on track. `-20` means it runs out before the reset, so spare it.

For why each model and effort was chosen for each job, see the [routing guide](docs/routing-guide.md).

## Example prompts

**One feature or bug**

> You are the coordinator. Fix issue #123. Give me a short plan with the jobs and their risk, then wait for my OK.

**Several tasks at once**

> You are the coordinator. Do issues #123, #130 and #131 in parallel, one task lead each. Show me the plan first. Tell me when each one is done, and ask before pushing.

**Research, no code changes**

> You are the coordinator. Send two helpers to find out why startup is slow. Read-only. Compare their answers and give me one recommendation.

**While you are away**

> full-auto: do issues #123 and #130. Stop before any push and give me a summary.

**A small question.** Ask directly in any thread. No coordinator needed:

> In config.go, what happens when the file is missing?

**A tiny fix.** The coordinator makes it itself, without a task lead. It still gets one review before a push:

> Fix the typo in the README and get it reviewed.

**Check what is running**

> Status: one line per task. What is done, what is running, and what do you need from me?

**Approve**

> Plan OK, go. / Push #123 and open the draft PR.

## Skills: short commands

Say one of these in your message to the coordinator.

**For changes and reviews**

| You say | What happens | Where it stops |
|---|---|---|
| **"council"** | One model from every AI company reviews a change and gives a score out of 10. The coordinator fixes real problems until Opus, Astra, and Neon agree, in at most 5 rounds. | Before the push |
| **"council opinion"** | One model from every AI company answers your question. The coordinator checks the answers, removes weak ones, and gives one recommendation. For a hard question, say "council opinion, deep": they then discuss it in up to 5 rounds. | After the answer. Nothing is changed |
| **"sol loop"** | One reviewer checks a change until it is approved. The quota tool picks it, so it is not always Sol. | Before the push |
| **"full send"** or "do this full stop" | The whole task without you: build, review, push, and PR. | PR is ready. You squash and merge |
| "file a PR" | Pushes the reviewed branch and opens a draft PR. | Draft PR |
| "babysit the PR" | Watches checks and comments, and fixes real problems. | PR is ready |
| "modernize #12" | Brings an old PR up to date, or shows that you no longer need it. | Before the push, unless you already approved opening its PR |
| "take over #12" | Finishes work that someone else started. | Asks for your OK on the plan |
| "catch me up" | A 15-second summary of an old thread. | After the summary |

**For thinking and understanding**

| You say | What happens | Where it stops |
|---|---|---|
| **"grill me"** | Asks you about a plan or idea, with its own advice for each question. You can answer "yes to all". | After a summary that you confirm |
| **"prototype"** | Builds something quick to click on, or three different designs. | You choose. The real version is a new task |
| "explain how X works" | One page about a feature. Add "and what is weak about it" for criticism. | After the answer |
| "wait, what?" | Explains the last message again in simpler words. | After the answer |
| "wizard" | Writes a script that leads you through accounts, keys, or website settings. Agents never see your secrets. | You run it |
| "retro" | Looks back at this thread and suggests up to five improvements. | You pick |

**For special topics.** You do not have to ask for these guides. The coordinator looks up which ones fit the task and gives the same ones to the builder and the reviewer. In an incident, it helps you directly:

| You say | What it is for |
|---|---|
| "diagnose this" | A bug that is hard to find, or something that is slow |
| "check accessibility" | Can everyone use this app or page? |
| "set this up with Podman" | Services in containers on your own computer or server |
| "add this to my homelab" | Home server, home network, and remote access |
| "write this in OpenTofu" | Creating servers and networks from code, also with Terraform |
| "make a playbook for this" | Setting up computers with Ansible |
| "check my Kubernetes files" | Clusters, such as k3s |
| "write a script for this" | Bash scripts that fail safely |
| "is my CI safe?" | GitHub Actions |
| "look for security holes" | Finding holes or leaked secrets, and checking if a finding is real (`security-check`) |
| "check my backups" | Backups, and testing that they can be restored |
| "incident" or "it's down" | A service is broken now, or someone may have broken in |
| "improve this skill" | Rules and skills for agents |

### Which one, and when?

```text
Idea is still vague ............ grill me
Not sure how it should look .... prototype
Hard decision .................. council opinion
Clear task, you are away ....... full send
Bug that comes back ............ diagnose this
Risky change is finished ....... council
Normal change is finished ...... nothing: a review always happens
PR is open ..................... babysit the PR
Back after a few days .......... catch me up
Before moving or upgrading ..... check my backups
Work was slow or annoying ...... retro
```

You don't have to remember these. When one clearly fits, the coordinator suggests it in one line, for example: "This would be a good moment for `council`." It never starts a command without you.

**Examples**

> council opinion: should the quota tool stay in Go or move to Rust?

> small council, high: is this plan for the settings page good enough?

> full send: fix issue #123.

"small council" asks only the `opus`, `sol`, and `neon` seats and saves quota. "high" sets `opus` and `neon` to `high` effort too.

For reviews, "council, only the big three" saves quota, "council 9" asks for a score of 9 instead of 8, and "council, up to 7 rounds" changes the limit.

**When you dictate,** prefer "full send". "Full stop" can look like punctuation, so the coordinator may ask what you meant.

## How reviews work

1. The first review always reads the whole change.
2. After a fix, the reviewer normally reads only the fix and what it affects. This saves quota.
3. For a **high-risk** change (such as agent rules or hard-to-undo architecture), the same premium reviewer may approve a small fix in a fix review; larger or design-changing fixes still get a full review by a fresh session.
4. For a **critical or security** change, any edit after the first review always gets a full review by a fresh session before it is approved (a small fix may go straight to that fresh full review).

## Sub-agent or separate thread?

| | Sub-agent | Separate thread |
|---|---|---|
| Who starts it | The coordinator, or a task lead for its reviewer | You, or the coordinator when you ask |
| Who follows it | The agent that started it. T3 wakes it at the end | You |
| Best for | Almost all tasks and reviews | One long task you want to steer yourself |
| Your chat stays | In one place | Split over several threads |

**Use sub-agents by default.** You can still open one from its link to see what it is doing. For a separate thread, say:

> Start a separate thread for the settings redesign, in its own worktree. I will steer it myself.

The quota tool chooses the model there too. If you want a certain one, start the thread yourself.

You can also keep **one coordinator per project**, each on a different plan. Avoid two coordinators in the same project, because they would edit the same files.

**Settled threads.** Agents inside a settled thread cannot start new work: no sub-agents, new threads, refreshes, or new-task sends. The start check refuses them for every model. If you see this, unsettle the thread, or start a new thread yourself.

## T3 delegation settings

The coordinator sets these. You only need them if you want something different.

| Setting | Meaning | Normal choice |
|---|---|---|
| `isolation: worktree` | The agent gets its own copy of the code | Task leads |
| `isolation: shared` | The agent uses the copy of whoever started it | Reviewers, builders and helpers |
| `mode: async` | Runs in the background, and T3 wakes the parent | Always |
| model and effort | Which model, and how hard it thinks | From the quota tool |

**You want another plan?** Type this yourself in a terminal, for example `t3-quota-mcp override codex`. It prefers that plan for one start in the next 15 minutes, if the job has a route there and the plan is not too low or full. Agents may never run it. This also helps when a provider is down, because the tool cannot see that. To spend a plan's last weekly percent before its reset instead, see [Owner quota controls](#owner-quota-controls).

**What was started, and why?** `t3-quota-mcp starts` shows the latest decisions.

## Owner quota controls

You set the quota tool's limits yourself, in a terminal. Only you may make changes.
The tool refuses changes inside a T3 Code thread and logs change requests.

- `t3-quota-mcp status` shows every plan's windows, remaining %, reset times, weekly pace,
  floors and cap with their sources, override expiry, running slots and the settings path.
  Missing readings show as `Unknown` and unsupported windows as `N/A`.
- `t3-quota-mcp floor <global|plan> <5h|weekly> <pct>` changes a soft-stop floor (defaults: 15% of
  the 5-hour window, 10% of the week). `reset` removes that setting. Setting `global` clears
  the per-plan values for that window.
- `t3-quota-mcp cap <global|plan> <5h%> <max>` changes the low-session slot cap (default: at 40% or
  less of the 5-hour window left, one agent at a time, including reviews). `off` disables it, `reset` removes the setting.
  A global change clears all plan caps. Plans without a 5-hour window, such as Cursor and Mistral Vibe, have no cap.
- `t3-quota-mcp override weekly <plan>` lets new starts spend that plan's remaining weekly percent
  (still above 0%) until its next known reset, including the reset date you entered for Mistral
  Vibe. It never bypasses 0% weekly, an active lockout, or the 5-hour floor, and
  `t3-quota-mcp override weekly <plan> clear` removes it. This is separate from `t3-quota-mcp override <plan>` above, which prefers one start
  for 15 minutes.
- `t3-quota-mcp mistral <used percent> <YYYY-MM-DD>` enters the used percent and reset date that
  Mistral Vibe does not report. `t3-quota-mcp mistral` shows the entry and its age;
  `t3-quota-mcp mistral clear` removes it.

Floors, caps, and weekly overrides live in `$XDG_CONFIG_HOME/t3-quota-mcp/settings.json` (fallback `~/.config/t3-quota-mcp/settings.json`)
and are read fresh on every call, so no restart is needed. A malformed file blocks new starts
until you fix it. Mistral's hand-entered numbers live separately in `mistral.json` next to the
quota cache and never block starts when missing or stale. Full reference: [tools/t3-quota-mcp/README.md](tools/t3-quota-mcp/README.md#owner-controls).

## When a plan runs low

Each plan has a **soft stop** at 15% of the 5-hour window or 10% of the week (built-in defaults; you can change them, see [Owner quota controls](#owner-quota-controls)). Separately, at 40% or less of the 5-hour window only one agent runs per plan at a time (see the `cap` command under [Owner quota controls](#owner-quota-controls)). If another plan reaches its soft stop, the quota tool simply uses the remaining plans. If the **coordinator's own plan** reaches it:

- Work that already started may finish, even below the floor. Nothing is cut off.
- The coordinator starts no **new** tasks. It writes a handoff file, tells you its name, and waits until the running tasks are finished.
- Then it gives you a prompt for a new thread on another plan, like this:

> You are the coordinator. Continue from `.tmp/handoffs/coordinator-2026-12-22-1430.md`. Check the quota tool first.

Only one coordinator works at a time, so wait for that prompt. If the old plan is completely empty and the prompt never comes, start the new thread yourself with the same text and the file name you were given. It collects the missing results from the task threads. If it cannot confirm that a task belongs to the old coordinator, it asks you first.

The rest is yours for small questions. If a thread ignores the limit, write: "Coordinator stop now."

**Start a fresh thread** after each milestone, or when the context meter passes about 150,000 tokens. Every reply rereads the whole thread, so long threads are expensive.

You can also let long threads compact earlier across all projects in your personal settings: set `"autoCompactWindow": 200000` in `~/.claude/settings.json` ([Claude settings reference](https://code.claude.com/docs/en/settings-reference)) and `model_auto_compact_token_limit = 200000` in `~/.codex/config.toml` ([Codex config reference](https://learn.chatgpt.com/docs/config-file/config-reference)). No job is refused because of a thread's size.

## If all plans are empty

If Ollama and this model are already installed, you can ask small questions in a terminal. It is free and runs only on your computer:

```bash
ollama run gemma4:e4b
```

Don't use it for code. In a small test its code was wrong while its own tests passed. Agents never use local models on their own.

## Use these files in another project

This repository is the master copy. Make changes here first, then copy them out. Agents need your OK for this, because it touches another project.

Projects that copy these files get the route check with their next copy. **First install a quota tool that is new enough** (`make -C tools/t3-quota-mcp install`): with one that does not know `--route`, every start there is refused.

**Before you merge a change to the shared files,** try it on each project. This works in a temporary copy, runs that project's own checks, and changes nothing in the project. The checks run on your computer, so use it only for your own projects:

```bash
make copy-try TO=~/path/to/project
```

It copies the last commit of the branch you are on here (`HEAD`), so commit your change first. `make copy` takes `origin/main`, so it brings only what is merged and fetched. `REF=<commit>` chooses another version for both.

**To copy the merged files,** create a new branch in the project, then run this here:

```bash
git fetch origin
make copy TO=~/path/to/project
```

- **The first time,** the project needs an `AGENTS.md`. Copy it by hand to the new branch, and rewrite only **Section 9** for that project. Also add `CLAUDE.md` and `GEMINI.md`, each with only the line `@AGENTS.md`, because the command does not bring them. Commit all of it, because the command stops at uncommitted files. Then add `SKILLS=links`, or `SKILLS=copies` if the project's checks refuse links. After that, the command remembers it.
- **It keeps** the project's Section 9 and its own skills. List those skills in Section 9.
- **It adds the quota check** to the project's settings for Claude, Codex, Gemini, Mistral Vibe, Cursor, and Grok, and keeps the other settings. Trust it there once in Codex and Grok, and in Vibe if the folder is not trusted yet.
- **It stops without copying anything** if the project changed a shared file itself. Bring that change here first. It also stops if Git ignores a new file there, because your commit would miss it, and if Git was told to hide changes to a shared file.
- **It writes the version** to `.agents/skills/shared.json`, removes shared skills that no longer exist, and never commits. Run the project's checks and get a review as usual.
