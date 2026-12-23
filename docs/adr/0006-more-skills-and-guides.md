# 0006: More skills, guides, and suggestions

Status: Accepted (owner, 2026-12-23)

The owner chose the skills on 2026-12-23 and left the selection for infrastructure work to the
coordinator. Later that day the owner added OpenTofu, Ansible, Bash, Kubernetes, and homelab, and
accepted the rule for guides below.

## Context

The skills from [ADR 0005](0005-shared-skills.md) cover reviews and PRs. The owner also wants help
with unclear ideas, hard bugs, prototypes, setup steps, accessibility, and infrastructure, and a
hint when a skill would fit.

Checked on 2026-12-23. All sources use the MIT licence. Commits and authors are in the
[third-party notices](../../.agents/skills/LICENSE-third-party.md).

| Source | Used | Left out, and why |
|---|---|---|
| mattpocock/skills | seven skills | the rest overlaps with our rules |
| addyosmani/agent-skills | accessibility, and the summary for `grill-me` | the rest overlaps with our rules |
| poteto/how | `how` | its fixed list of old models |
| obra/superpowers | nothing | it starts skills by itself and brings its own planning and worktree rules |
| thetechgy/agent-engineering-baseline | Podman, GitHub Actions, Ansible | the rest does not fit our work |
| BagelHole/DevOps-Security-Agent-Skills | nothing | it downloads unchecked programs and uses root scripts |

Only text was adapted, plus one Bash script for `wizard`. Nothing is installed.

## Decision

- Add eighteen skills. `backup-restore`, `incident`, `opentofu`, `bash-scripts`, `kubernetes`, and
  `homelab` are written for this project.
- **Commands and guides.** Commands start only when the owner asks, or from a command that the owner
  started. Guides, such as `podman`, only explain how to do a kind of work, so the coordinator or a
  task lead may open them when the task fits. Guides never give permission for anything. Containers
  still run only through the audited runner.
- **Suggestions are a rule, not a program.** The coordinator may suggest one command in one line.
- One file holds the notices for all sources.

## Other options

- **Install the original collections:** updates come by themselves, but they contradict our rules
  and load many descriptions into every thread.
- **A hook that suggests skills while the owner types:** more reliable, but each AI tool needs its
  own version, and it is untested in T3 Code. It can be added later.
- **Only commands, no guides:** simpler, but the owner would have to remember to ask for the
  Podman guide in every container task.

## Consequences

- The descriptions of all 28 skills are loaded in every thread, about 1,400 tokens. Remove skills
  that nobody uses.
- Agents may forget to suggest a skill, because nothing enforces it.
- Podman and GitHub change. The guides tell agents to check the official docs.
- Improvements in the sources must be brought over by hand.
