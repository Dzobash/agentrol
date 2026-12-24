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

## Why

I pay for several small AI subscriptions. One long session could empty one of them
by noon and leave nothing for a quick question, while the others sat unused until
their weekly reset.

Other people have also written good skills for AI agents: for reviews, finding bugs, or
planning. But each collection comes with its own way of working, and some rules clash.

agentrol brings this together. I copy the first three parts into each of my projects:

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
| Codex | Coordinator, standard and hard engineering, reviews |
| Google Antigravity | Coordinator, long tasks, reviews |
| Mistral Vibe | Small tasks, writing, second opinions |
| Grok | Research, looking for security holes, second opinions |

## Use it

You need [T3 Code](https://github.com/pingdotgg/t3code) and at least two AI
subscriptions that work with it. The quota tool needs Go 1.26 or newer to build.

1. Install the [quota tool](tools/t3-quota-mcp/README.md) and add it to T3 Code. Without it, the
   [quota check](.agents/hooks/README.md) refuses every new task.
2. Make your own copy of this repository, and edit the tables in `.agents/routing.md` and
   `tools/t3-quota-mcp/routes.json` so they list only the plans you have. `make check` compares the
   two. Then install the tool again. That copy is your master.
3. Copy `AGENTS.md` from it into each project, and rewrite only Section 9 there. `make copy` then
   brings the rest, as [HOW-TO.md](HOW-TO.md#use-these-files-in-another-project) describes.
4. Start a thread and follow [HOW-TO.md](HOW-TO.md).

## Limits

- This is young, and there is no release yet. The routing tables describe one
  person's plans, and the model list needs an update about once a month.
- The rules are instructions for AI agents. Agents normally follow them, but only the quota limit and
  the choice of plan and model are enforced technically, and [not in every AI tool](.agents/hooks/README.md).
- The quota tool reads files that T3 Code and the AI tools keep on your computer.
  An update of those programs can break it. Some plans, such as Mistral, report no quota.
- Tested on Linux only.

## More

[Documentation](docs/README.md) · [Contributing](CONTRIBUTING.md) ·
[Security](SECURITY.md) · [Decisions](docs/adr/README.md) ·
[Brand](docs/brand.md) · [Changelog](CHANGELOG.md) · [Licence](LICENSE) (MIT)

agentrol is an independent project. It is not affiliated with T3 Code or any of the
AI providers it mentions. Their names are trademarks of their owners.
