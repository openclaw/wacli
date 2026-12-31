# Shared Maintainer Skills

The Crabbox repository maintains the [Crabbox skill](https://github.com/openclaw/crabbox/tree/6b3bbea1b6b999e440c5f945280e2a58841602f9/skills/crabbox).
If the skill is missing, install it before running Crabbox proof. For a fresh
install, follow the [Crabbox agent guide](https://github.com/openclaw/crabbox/blob/main/docs/integrations/agents.md).
Use an empty `crabbox` destination in a skill discovery directory you control
that resolves outside any shared catalog checkout. Keep a working installation
active until you can follow the owner guide's staged migration and rollback
instructions.

For intentionally pinned legacy catalog checkouts, use the documentation for
that release ([Agent Skills v0.10.0](https://github.com/openclaw/agent-skills/tree/v0.10.0)
or [Agent Skills v0.9.1](https://github.com/openclaw/agent-skills/tree/v0.9.1)).

Read the complete installed `~/.agents/skills/crabbox/SKILL.md` and its required
references before use. Honor an alternate installation location configured by
the operator. If the skill is missing, report that prerequisite.

Repository test, platform, live-access, and approval rules still apply. Installing
a skill grants no credentials or authority to run remote or live operations.
Make shared skill changes in the Crabbox repository.
