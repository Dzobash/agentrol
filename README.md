# agentrol

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/agentrol-logo-dark.svg">
    <img src="docs/assets/brand/agentrol-logo.svg" alt="agentrol" height="80">
  </picture>
</p>

<p align="center">
  <b>Get the most out of the AI subscriptions you already pay for.</b><br>
  My rules, model routing, and skills for AI coding agents that share the work and check each other.
</p>

## Why this project exists

T3 Code works great when you have large AI plans. But on smaller, budget subscriptions
it is hard to squeeze maximum utilization out of each plan without burning one dry
while the others sit half-unused.

agentrol exists to solve that: smarter routing and quota guardrails so you pull the
most real work out of the plans you already pay for.

From my own experience on entry-level plans, here is how I rank value for money:

1. **Anthropic (Claude)** — top overall quality.
2. **Google (Gemini / Antigravity)** — strong balance of capability and quota.
3. **Mistral (Mistral Vibe)** — best budget workhorse: for the lowest price, it delivers
   far more everyday coding, docs, and exploration mileage.

OpenAI (Codex) at the lowest tier has strong models (great for reviews), but on the
entry-level plan it runs out too fast to be a daily coding workhorse. On a small budget,
Mistral gives much better value as a workhorse.

## Why

I pay for several small AI subscriptions. One long session could empty one of them
by noon and leave nothing for a quick question, while the others sat unused until
their weekly reset.

Other people have also written good skills for AI agents: for reviews, finding bugs, or
planning. But each collection comes with its own way of working, and some rules clash.

agentrol brings this together. I copy its rules, routing, and skills into each of my projects, and install the
tool once:

- **Rules** that every agent follows, whichever company made it.
- **Routing** that picks a model and a subscription for each task.
- **Skills** for work that comes back often, many of them adapted from other people.
- **A small tool** that shows agents how much quota is left.

## How it works

You talk to one agent, the coordinator. It hands each task to an agent on the plan
that has the most to spare, and a model from another company reviews the result.

```text
You
 └─ Coordinator            plans, hands out work, reports to you
     ├─ Task lead A        builds on one plan
     │   └─ Reviewer       checks it with a model from another company
     └─ Task lead B        works at the same time on another plan
```

- **Even use.** At every start, the quota tool compares the quota left with the time left in
  the week and picks a plan that would otherwise go to waste.
- **A reserve for you.** No new task starts on a plan with 15% or less of its 5-hour
  limit left, or 10% or less of its weekly limit. At 40% or less of the 5-hour window,
  one agent runs per plan at a time. Work that is already running may finish. You can
  tune these limits yourself with `t3-quota-mcp status`, `floor`, `cap`, and
  `override weekly`.
- **The right model for the job.** Small tasks go to small models, risky ones to the
  strongest. High-risk work pairs a standard lead with a premium review; only critical
  and security changes need a premium lead.
- **Settled threads stay closed.** A settled thread cannot start new sub-agents. Unsettle
  it or start a new thread.
- **You decide.** Agents show a plan first, and ask before they publish anything.

## What is in here

| File | What it is |
|---|---|
| [HOW-TO.md](HOW-TO.md) | **Start here:** how to work with the coordinator, with example prompts |
| [AGENTS.md](AGENTS.md) | The rules every agent follows |
| [.agents/routing.md](.agents/routing.md) | Which model does what, and how a plan is chosen |
| [.agents/publishing.md](.agents/publishing.md) and [.agents/dependencies.md](.agents/dependencies.md) | Steps that agents open only when they need them |
| [.agents/skills/](.agents/skills/README.md) | 29 skills: commands that you start, and guides that the coordinator picks for a task |
| [tools/t3-quota-mcp](tools/t3-quota-mcp/README.md) | The tool that tells agents how much quota each plan has left |

## Skills

A skill is a short instruction file for one kind of work. There are two kinds:

- **Commands** start only when I ask for them.
- **Guides** explain how to do something well, such as Podman, Kubernetes, backups, or
  accessibility. The coordinator looks up which ones fit a task and gives them to the agents
  that work on it. A guide never gives permission for anything.

These are the ones I expect to use most:

| I say | What happens |
|---|---|
| "grill me" | Asks me questions until the plan is clear |
| "council opinion" | One model from every available maker answers, weak answers are removed, and hard questions get more rounds |
| "council" | One model from every available maker reviews a change, and it is fixed until the three strongest agree, for up to five rounds |
| "full send" | Does the whole task up to a PR that I merge |
| "diagnose this" | Finds the real cause of a bug before changing code |

The [full list](.agents/skills/README.md) has all of them, and [HOW-TO.md](HOW-TO.md) says when to use which.

### Where they come from

Most of the skills are other people's ideas. I adapted them to these rules, for example so that
agents never merge by themselves. Thank you to:

| Author | Project | Used for |
|---|---|---|
| Theo Browne | [tstack](https://github.com/t3dotgg/tstack) | The review council, "full send", working with PRs, and more |
| Matt Pocock | [skills](https://github.com/mattpocock/skills) | "grill me", diagnosing bugs, prototypes, wizards, and more |
| Addy Osmani | [agent-skills](https://github.com/addyosmani/agent-skills) | Accessibility, and the summary at the end of "grill me" |
| Lauren Tan | [how](https://github.com/poteto/how) | Explaining how code works |
| Travis McDade, with a part from GitHub | [agent-engineering-baseline](https://github.com/thetechgy/agent-engineering-baseline) | Podman, Ansible, and safe CI |
| Anthropic | [claude-code-security-review](https://github.com/anthropics/claude-code-security-review) | Looking for security holes |

All of these use the MIT licence. The [notices](.agents/skills/LICENSE-third-party.md) list every
source and the skills written for this project.

## My setup

This is what I use. The exact models are in the [routing tables](.agents/routing.md).

| Subscription | Main job |
|---|---|
| Claude | Coordinator, hard engineering, reviews |
| Codex | Standard and hard engineering, reviews |
| Google Antigravity | Coordinator, long tasks, reviews |
| Mistral Vibe | Small tasks, writing, second opinions |
| Grok, through a Cursor subscription | Research, looking for security holes, second opinions |

## Use it

You need [T3 Code](https://github.com/pingdotgg/t3code) and at least two AI
subscriptions that work with it. The quota tool needs Go 1.26 or newer to build.

1. Install the [quota tool](tools/t3-quota-mcp/README.md) and add it to T3 Code. Without it, the
   [quota check](.agents/hooks/README.md) refuses only the start types it recognises by name.
2. Make your own copy of this repository. That copy is your master. Make it
   [list only the plans you have](#customizing-plans--routes), run `make check`, and commit. Bring the
   change to `main` of your copy and push it, because `make copy` takes `origin/main`. Without a
   remote, add `REF=main` to that command. Then install the tool again and restart T3 Code.
3. In each project, create a branch, copy `AGENTS.md` there, and rewrite only its Section 9. Add
   `CLAUDE.md` and `GEMINI.md`, each with only the line `@AGENTS.md`, and commit. `make copy` then
   brings the rest, as [HOW-TO.md](HOW-TO.md#use-these-files-in-another-project) describes.
4. Start a thread and follow [HOW-TO.md](HOW-TO.md).

**Privacy:** Mistral may train on the code that its models see, unless you turn that off. Grok needs
Privacy Mode in Cursor. Do both [settings](HOW-TO.md#one-time-setup) before the first task.

`make check` warns if you have no list of personal patterns. The list is optional. The Git hooks are
too, but once `make setup` has turned them on, every push needs Betterleaks. [CONTRIBUTING.md](CONTRIBUTING.md)
explains both.

## Limits

- This is young, and there is no release yet. The routing tables describe one
  person's plans, and the model list needs an update about once a month.
- The rules are instructions for AI agents. Agents normally follow them, but only the quota limit and
  the choice of plan and model are enforced technically, and [not in every AI tool](.agents/hooks/README.md).
- The quota tool reads files that T3 Code and the AI tools keep on your computer.
  An update of those programs can break it. Some plans, such as Mistral, report no quota.
- Tested on Linux only. The quota tool also builds and runs on macOS and Windows, but file
  locking there works only within one process.

---

## Customizing plans & routes

Edit the same things in two files. `make check` compares them and names the part that differs.

| In `.agents/routing.md` | In `tools/t3-quota-mcp/routes.json` |
|---|---|
| Section 1: remove the routes you cannot use | `models` |
| Section 2: remove the plans you do not have | `limits` and `refresh` |
| Section 3 and [Councils](.agents/routing.md#councils): remove these routes from every row | `rows` |
| Sentences about an overflow route, about routes without security holes, or about low-risk trial routes, may stay | Remove the routes from `overflow`, `noSecurity`, and `lowRiskOnly` |

Keep a row that has no route left, with `—` in the table and `[]` in the file. The tool then refuses
such a job and says that this setup has no route for it. You can also give the row another route of yours.
When you add a subscription of your own, the plan and quota-target names are the ones
`t3-quota-mcp --dispatch` prints (the Dispatch gate section of [tools/t3-quota-mcp/README.md](tools/t3-quota-mcp/README.md)),
and the provider, model, and option IDs are the ones T3 Code's provider list offers. The quota tool
collects quota for its five built-in plans only, so a different provider needs code in the quota tool too.

**Two plans work, but some things are missing.** With only Claude and Codex, for example:

- **No second opinions** (`second`), which the rules ask for on critical and security changes. Add
  routes of both makers. The second opinion then usually comes from the same maker as the main review;
  a same-maker second opinion cannot satisfy a council's different-maker condition
  (`.agents/skills/council/SKILL.md`).
- **No search for security holes** (`security-search`). A Claude route fits, because the check of the
  findings (`security-verify`) uses Codex.
- **Smaller councils:** two core seats and no extra ones. They can approve a change only if one of the
  two makers wrote no part of it. An opinion council has two seats, and with fewer than three makers it
  asks the owner to confirm first.
- **Nothing to switch to in some rows:** `explore` has no route left (refused until you add one of
  yours, such as `sol@high`), `build` and `bulk` have only Haiku, and `news` has only Codex.
  `security-verify` has both `sol@high` and `opus@high`, and `authors=` removes the searcher's maker.
  These jobs wait when that plan is low or full.

## More

[Documentation](docs/README.md) · [Contributing](CONTRIBUTING.md) ·
[Security](SECURITY.md) · [Decisions](docs/adr/README.md) ·
[Brand](docs/brand.md) · [Changelog](CHANGELOG.md) · [Licence](LICENSE) (MIT)

agentrol is an independent project. It is not affiliated with T3 Code or any of the
AI providers it mentions. Their names are trademarks of their owners.
