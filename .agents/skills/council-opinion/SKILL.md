---
name: council-opinion
description: Ask models from every available maker the same question once, remove weak answers, and give one recommendation. Use when the owner says "council opinion" or "small council", or wants several opinions or "all models" on a question, idea, plan, or decision. Changes nothing. To review and fix a change, use council.
---

# Council Opinion

Many different views, one round, one clear answer. No edits, no scores, no loop.

The owner's request approves these launches. Run this only as the coordinator. Any other agent reports back instead.

## 1. Set the question

Write the question in one or two sentences, with the facts and limits a reader needs. Ask the owner first only if a different reading would change the answer. Leave out your own view and any favourite of the owner, because both steer the answers.

## 2. Pick the seats

Use one seat per maker, as [routing: Councils](../../routing.md#councils) lists them, after the quota gate.

- **Default:** every seat that is allowed and not blocked.
- **"small council":** only the three premium seats.
- **"high":** the premium seats use `high` effort.
- **Public-only seats** join only if they pass the data gate in `routing.md` Section 6. In doubt, leave them out.

Continue with at least three makers. With fewer, tell the owner and ask. Say in one line which seats are missing and why.

## 3. Ask

Launch all seats together with `delegate_task`: `role: "research"`, `isolation: "shared"`, fresh sessions. A seat without a free slot follows as soon as it can. Then end your turn. Use the brief template in `routing.md` with the role `helper`, and give every seat the same task:

```text
Answer on your own. Read-only: do not edit files, start agents, or contact anyone.
Question: <question>
Facts and limits: <facts>
Files to read: <paths, or none>
Reply in at most 40 lines:
1. Your answer in one sentence.
2. The strongest reasons, each with evidence: file:line, a source link, or "judgment".
3. The best argument against your answer.
4. What others may overlook.
5. How sure you are (low, medium, high), and what would change your mind.
```

Never show one seat another seat's answer. If a seat fails, retry as `routing.md` allows, or go on without it.

## 4. Remove weak answers

Wait for all seats. Then check each claim that matters for the decision against the files or the source.

**Drop** a point that is wrong, has no support although the decision depends on it, ignores a stated limit, or answers a different question. Drop a whole answer only if nothing useful is left.

**Never drop** a point because the model is small, because it stands alone, or because you disagree. One seat can be right against all others. Five seats that repeat the same unchecked claim are not evidence. If you cannot check an important point, keep it and mark it as unchecked.

## 5. Answer

Lead with the recommendation. It is your judgment of the evidence, not a vote count. Keep it short and in plain language:

- **Recommendation:** what to do and the main reason
- **They agree on:** the points that survived your check
- **They differ on:** each side and what decides it
- **Only one model saw:** useful ideas, with the model's name
- **Dropped:** one line per point or answer, with the model and the reason
- **Not sure:** open facts and how to settle them
- **Seats:** who answered, and who was missing

Stop there. An opinion approves nothing: it is not a review under `AGENTS.md` Section 7, and acting on it needs the normal plan and OK.
