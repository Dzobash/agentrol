# 0007: Bigger councils with scores and more rounds

Status: Accepted (owner, 2026-12-23)

The owner asked for more makers in the review council, a fitting score, and about five rounds. The
details below were left to the coordinator.

## Context

In [ADR 0005](0005-shared-skills.md), `council` had three premium reviewers, optional scores, and at
most three rounds. `council-opinion` had one round. The owner wants the other subscriptions to take
part, because they sometimes bring a different opinion, not because they are better.

## Decision

- **Every available maker reviews in round 1.** The three premium seats stay the core: they review in
  every round, and only they can approve. The other seats return only to check the fix of their own
  finding.
- **Every seat gives a score out of 10** with a fixed meaning. The target is 8 from each core seat.
  The verdict decides, and a low score counts only with a named improvement that can be confirmed.
- **At most five rounds.** Round 4 and later run only for a confirmed blocking finding.
- **Only the coordinator runs a council,** because only it sees how busy each plan is.
- **An opinion council can discuss a hard question** in up to five rounds. It stops when no new
  point comes up.

## Other options

- **Every seat in every round:** more checks of each fix, but up to 40 reviews and more false alarms.
  The owner can still ask for it.
- **Smaller models may approve too:** simpler, but it weakens the rule that risky changes need a
  premium reviewer.
- **Stop only at 10 out of 10:** clear, but it leads to changes that only please a reviewer. An
  average score hides that models judge differently.
- **Three rounds as before:** cheaper, but the owner finds it too few for complex work.

## Consequences

- A review council starts up to eight agents in round 1, or six in a private project. It costs more
  quota and time, so it is for risky or complex changes.
- More seats also bring more false alarms. The coordinator has to check each finding.
- Look at this again after about five councils: did the extra seats find anything real?
