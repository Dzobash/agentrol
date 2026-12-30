# Is a Kimi subscription worth adding?

| | |
|---|---|
| **Status** | Investigated, not added |
| **Facts checked on** | 2026-12-23. Prices, terms, scores, and versions change, so check the sources again |
| **Tracked in** | Issue #6 of this repository |

This page is about one narrow use: a coordinator agent starts Kimi for short, read-only second
opinions, on a personal subscription. It is not a general review of Kimi, and nothing was
installed or tested. Everything here comes from published sources.

## Conclusion

**Not now.** Kimi K3.2 Flash looks like good value, but it would add little to the models that
are [already in use](../../.agents/routing.md), and some questions are still open:

1. **Terms:** subscriptions are ["for personal interactive use only"](https://www.kimi.com/code/docs/en/kimi-code/community-guidelines.html),
   not for "non-interactive automation". Third-party coding tools are allowed. We found nothing
   that says if tasks started by another agent count as interactive. Only Moonshot can answer that.
2. **Benefit:** the opinion council already has models from seven makers. Kimi scores well below the models we use for main reviews.
3. **Privacy:** Kimi's [general privacy policy](https://platform.kimi.ai/docs/agreement/userprivacy)
   allows training on prompts and files, with an opt-out on request. It does not name Kimi Code
   subscriptions used through other tools, so we could not confirm what applies there. Until that
   is clear, we would give Kimi only public material. The quota tool no longer has routes for public
   work only ([ADR 0012](../adr/0012-more-routes-security-jobs-and-a-mistral-pace.md)), so nothing
   would enforce that.
4. **Security:** for two published flaws, we could not confirm if the current version is
   affected or fixed (see below).
5. **Quota:** [`t3-quota-mcp`](../../tools/t3-quota-mcp/README.md) does not support Kimi or
   monthly limits, so the quota gate would never offer it.

The best argument for it is that one month costs little and adds one more independent maker.

## What we found

**Model:** Kimi K3.2 Flash was [released on 2026-12-21](https://www.kimi.com/code/docs/en/kimi-code/whats-new.html).
It has a context of 1M tokens and the effort levels `low`, `high`, and `max`.

| Model | Artificial Analysis v5.1 |
|---|---|
| Opus 5.6 high (from our routing file) | 61 |
| [Gemini Helium xhigh](https://artificialanalysis.ai/models/gemini-helium) | 55 |
| **[Kimi K3.2 Flash max](https://artificialanalysis.ai/models/kimi-k3-2-flash)** | **43** |
| [Kimi K3.1 Pro max](https://artificialanalysis.ai/models/kimi-k3-1-pro) | 43 |
| [Muse Ember 1.1 max](https://artificialanalysis.ai/models/muse-ember-1-1) | 37 |
| [DeepSeek V4.1 Flash 1017 max](https://artificialanalysis.ai/models/deepseek-v4-1-flash-1017) (the version we use) | 31 |
| [Mistral Large 4 high](https://artificialanalysis.ai/models/mistral-large-4) | 24 |

**Plan:** [Plus costs $19 a month](https://www.kimi.ai/help/membership/membership-pricing)
(price page from 2026-10-19, tax may be added). It has a
[5-hour limit and a shared monthly limit](https://www.kimi.ai/help/kimi-code/benefits). We found
no exact amounts.

**T3 Code:** the registry entry to use is **Kimi Code** (`kimi-code`). The older
**Kimi CLI (Legacy)** is [archived](https://github.com/MoonshotAI/kimi-cli).

**Tool:** [Kimi Code](https://github.com/MoonshotAI/kimi-code) 2.10.2 is actively maintained and
has an MIT licence. These flaws were already public:

| Flaw | State on 2026-12-23 |
|---|---|
| [CVE-2026-17534](https://www.cve.org/CVERecord?id=CVE-2026-17534) | Fixed in 0.27.0 |
| [CVE-2026-95660](https://www.cve.org/CVERecord?id=CVE-2026-95660) | Fixed in 0.31.1 |
| [CVE-2026-126757](https://www.cve.org/CVERecord?id=CVE-2026-126757) | Listed for versions up to 2.5.2. We could not confirm the state of 2.10.2 |
| [CVE-2026-139889](https://www.cve.org/CVERecord?id=CVE-2026-139889) | Listed for versions up to 2.5.2. We could not confirm the state of 2.10.2. One [proposed fix](https://github.com/MoonshotAI/kimi-code/pull/4761) was not merged yet |

The last one matters most here: in affected versions, disabled tools can become available again,
and a read-only helper depends on them staying disabled.

## What the other models said

We asked six models the same question with the
[`council-opinion`](../../.agents/skills/council-opinion/SKILL.md) skill: Opus 5.6, GPT-6.3-Astra,
Gemini 4 Neon, Mistral Large 4, GLM-5.3, and DeepSeek V4.1 Flash. These are opinions, not test
results.

- **All six said "not now".**
- **They differ on a later role.** Most would use Kimi for second opinions, and GLM also for small
  building tasks. Neon would add it only if it becomes good enough for main reviews or replaces
  another plan.
- **A useful test from Astra:** count how often Kimi finds something correct and important that
  every other model missed.

## When to look again

Look again when the terms are clear **and** it is confirmed that the version to be installed has
fixes for both unconfirmed flaws. An offer of Kimi through a
plan that is already in use would also be a reason.

A trial would then be one month, read-only, and with public material only. It needs a decision on
quota, an [ADR](../adr/README.md), and a reviewed change to the routing file.
