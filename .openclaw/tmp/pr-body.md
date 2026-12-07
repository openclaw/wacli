## What Problem This Solves

wacli still uses the November PR-writing guidance. This synchronizes its author prompts with the frozen December 7 OpenClaw template, so authors are asked to explain what prompted a change, why they chose the approach, and what their evidence actually shows.

## User Impact

PR authors get the updated guidance. There is no CLI behavior change, no new flags or environment variables, and no change to the rendered template headings or layout. Existing wacli validation and title rules remain in AGENTS.md.

## Why This Change Was Made

The template is copied byte-for-byte from [the requested frozen source](https://github.com/openclaw/openclaw/blob/71409ad27f1212c5682f4e7f3e0191f50639e35a/.github/pull_request_template.md), rather than maintaining another adapted variant. The existing WhatsApp privacy and disposable-store evidence rule moves to AGENTS.md so it is not lost. No author guide, automation, policy gate, or test is added. The source's OpenClaw examples and CONTRIBUTING.md reference are intentionally retained verbatim; wacli has no local CONTRIBUTING.md.

## Evidence

- The template's Git blob is exactly `845062eb5dae8101e67cf428923310aa316fd3ed`; filename and case are unchanged.
- Markdown outside HTML comments is byte-identical before and after, so there is no rendered template layout change requiring screenshots.
- Inspected tracked template/literal consumers; no dependent parser, workflow, or heading consumer was found.
- November template PRs #577 and #589 are already merged; no open overlapping template PR was found.
- Independent Codex review found no actionable P0–P2 findings.
- The full AGENTS.md gate passed with Go 1.27.4: formatting, vet, deadcode, plain/FTS tests, Windows cross-compilation, cgo-required check, 32 documentation/release-script tests, build, docs-site build, and whitespace validation. The first test attempt hit the host's overly long temp socket paths; rerunning with a short private TMPDIR passed without code changes. No live WhatsApp account was used.

Requested by @hannesrudolph.

## Work sessions

Linked for team reference; these sessions aren’t public.

- [Discussion, implementation and verification](https://team.openclaw.ai/chat/roboclaw/~key/dashboard/53a61e6b-5ec2-469f-9a05-08c840a52254)
