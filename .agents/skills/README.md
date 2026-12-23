# Skills

Ready-made ways of working that the owner starts with a short phrase. [`AGENTS.md`](../../AGENTS.md) and [`routing.md`](../routing.md) govern every skill. If a skill and those files disagree, those files win.

| Skill | The owner says | Result |
|---|---|---|
| [council](council/SKILL.md) | "council" | Three makers review a change, and it is fixed until they agree |
| [council-opinion](council-opinion/SKILL.md) | "council opinion", "ask all models" | Every maker answers a question once, and weak answers are removed |
| [sol-loop](sol-loop/SKILL.md) | "sol loop" | One independent reviewer checks a change until it is approved |
| [full-stop](full-stop/SKILL.md) | "full send", "do this full stop" | The task is done up to a PR that is ready for the owner to merge |
| [file-pr](file-pr/SKILL.md) | "file a PR" | A draft PR with review evidence |
| [babysit-pr](babysit-pr/SKILL.md) | "babysit the PR" | Checks and comments are watched and handled |
| [modernize](modernize/SKILL.md) | "modernize" | An old PR is updated, or found to be unneeded |
| [takeover](takeover/SKILL.md) | "take over" | Someone else's unfinished work is completed |
| [catch-up](catch-up/SKILL.md) | "catch me up" | A short summary of an old thread and its next step |
| [leaving-pr-comments](leaving-pr-comments/SKILL.md) | (used by other skills) | The format for comments on GitHub |

Codex and Antigravity read this folder directly. Claude Code reads the links in `.claude/skills/`, one for each skill. After adding a skill, add its link: `ln -s ../../.agents/skills/<name> .claude/skills/<name>`.

Adapted from [tstack](https://github.com/t3dotgg/tstack) at commit `b4260d8`, under its [MIT licence](LICENSE-tstack). `council-opinion` is new.
