# agentrol

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/agentrol-logo-dark.svg">
    <img src="docs/assets/brand/agentrol-logo.svg" alt="agentrol" height="80">
  </picture>
</p>

<p align="center">
  <b>Get the most out of the AI subscriptions you already pay for.</b><br>
  agentrol spreads coding work evenly over all of them, so none runs dry in the middle of the day.
</p>

## Why

I pay for several small AI subscriptions. One long session could empty one of them
by noon and leave nothing for a quick question, while the others sat unused until
their weekly reset. agentrol is a set of rules and a small tool that make AI agents
share the work.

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

- **Even use.** The coordinator compares the quota left with the time left in the
  week and prefers plans that would otherwise go to waste.
- **A reserve for you.** No new task starts on a plan with 15% or less of its 5-hour
  limit left, or 10% or less of its weekly limit. Work that is already running may finish.
- **The right model for the job.** Small tasks go to small models, risky ones to the
  strongest.
- **You decide.** Agents show a plan first, and ask before they publish anything.

## What is in here

| File | What it is |
|---|---|
| [HOW-TO.md](HOW-TO.md) | **Start here:** how to work with the coordinator, with example prompts |
| [AGENTS.md](AGENTS.md) | The rules every agent follows |
| [.agents/routing.md](.agents/routing.md) | Which model does what, and how a plan is chosen |
| [.agents/skills/](.agents/skills/README.md) | Short commands, such as a council of several models |
| [tools/t3-quota-mcp](tools/t3-quota-mcp/README.md) | The tool that tells agents how much quota each plan has left |

## My setup

This is what I use. The exact models are in the [routing tables](.agents/routing.md).

| Subscription | Main job |
|---|---|
| Claude | Coordinator, hard engineering, reviews |
| Codex | Coordinator, standard and hard engineering, reviews |
| Google Antigravity | Coordinator, long tasks, reviews |
| Mistral Vibe | Small tasks, writing, second opinions |
| Muse and Grok | Research and second opinions, for public material only |

I start most work with a short command. These are the ones I expect to use most:

| Command | What it does |
|---|---|
| "grill me" | Asks me questions until the plan is clear |
| "council opinion" | One model from every maker answers, and weak answers are removed |
| "council" | Three models from three makers review a change until they agree |
| "full send" | Does the whole task up to a PR that I merge |
| "diagnose this" | Finds the real cause of a bug before changing code |

There are [more skills](.agents/skills/README.md), also for a homelab, containers, Kubernetes,
OpenTofu, Ansible, CI, backups, and accessibility. Many are adapted from work by Theo Browne, Matt Pocock, Addy Osmani, Lauren Tan,
Travis McDade, and GitHub. Thank you! The [notices](.agents/skills/LICENSE-third-party.md) list
every source.

## Use it

You need [T3 Code](https://github.com/pingdotgg/t3code) and at least two AI
subscriptions that work with it. The quota tool needs Go 1.26 or newer to build.

1. Build the [quota tool](tools/t3-quota-mcp/README.md) and add it to T3 Code.
2. Make your own copy of this repository, and edit the tables in `.agents/routing.md` so
   they list only the plans you have. That copy is your master.
3. Copy `AGENTS.md`, `.agents/`, and `.claude/skills/` from it into each project. Rewrite only
   Section 9 of `AGENTS.md` there.
4. Start a thread and follow [HOW-TO.md](HOW-TO.md).

## Limits

- This is young, and there is no release yet. The routing tables describe one
  person's plans, and the model list needs an update about once a month.
- The rules are instructions for AI agents. Agents normally follow them, but nothing
  enforces them technically.
- The quota tool reads files that T3 Code and the AI tools keep on your computer.
  An update of those programs can break it. Some plans, such as Mistral, report no quota.
- Tested on Linux only.

## More

[Documentation](docs/README.md) · [Contributing](CONTRIBUTING.md) ·
[Security](SECURITY.md) · [Decisions](docs/adr/README.md) ·
[Brand](docs/brand.md) · [Changelog](CHANGELOG.md) · [Licence](LICENSE) (MIT)

agentrol is an independent project. It is not affiliated with T3 Code or any of the
AI providers it mentions. Their names are trademarks of their owners.
