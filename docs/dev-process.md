# Dev process: automation and agent rules

How this repository keeps product code, agent guidance, examples, CI, and external business memory aligned.

## Overview

SynaMCPs treats **this repo as the technical source of truth**. Cursor rules and skills steer agents during coding sessions. `SKILLS.md` plus `scripts/examples/` document public automation for humans and CI. User-visible feature work also syncs outward to `../businessflow` and the landing. Durable session knowledge can be saved to the **syna-brain** MCP.

```mermaid
flowchart TB
  subgraph session [Cursor agent session]
    User[Developer request]
    Rules[".cursor/rules/*.mdc\nalwaysApply"]
    Skills[".cursor/skills/*/SKILL.md"]
    Code[Product code and tests]
    User --> Rules
    Rules -->|"businessflow-sync"| Skills
    Rules -->|"syna-brain-memory"| Skills
    Skills --> Code
  end

  subgraph product [This repository]
    Code --> API["REST / MCP / docs"]
    Code --> SkillsMD["SKILLS.md"]
    Code --> Examples["scripts/examples/"]
    Code --> SecureEx["examples/securebus/"]
  end

  subgraph ci [GitHub Actions]
    PR[Pull request]
    ExSmoke["examples.yml\nmake examples-smoke"]
    Docker["docker.yml\nimage build"]
    PR --> ExSmoke
    PR --> Docker
    SkillsMD --> ExSmoke
    Examples --> ExSmoke
  end

  subgraph external [Sibling / MCP]
    BF["../businessflow\nfeatures and sales"]
    Landing["../synamcps-landing"]
    Brain["user-syna-brain MCP\nsecond memory"]
  end

  Skills -->|"sync-businessflow-feature"| BF
  BF --> Landing
  Skills -->|"save-syna-brain-memory"| Brain
```

## Cursor rules (always on)

Rules live in [`.cursor/rules/`](../.cursor/rules/) and use `alwaysApply: true`, so every agent session in this project sees them.

| Rule | Purpose |
|------|---------|
| [`businessflow-sync.mdc`](../.cursor/rules/businessflow-sync.mdc) | After user-visible product changes, run the businessflow sync skill before calling the work complete. Do not market roadmap as GA; do not invent pricing, evidence, or dates. |
| [`syna-brain-memory.mdc`](../.cursor/rules/syna-brain-memory.mdc) | After meaningful server-logic or UI work (or when asked to remember), save a durable summary via the syna-brain skill. No secrets in memory notes. |

Rules are short pointers. Detailed steps live in skills.

## Cursor skills (how-to)

Skills live in [`.cursor/skills/`](../.cursor/skills/). Agents read and follow them when a matching rule or task triggers.

| Skill | When |
|-------|------|
| [`sync-businessflow-feature`](../.cursor/skills/sync-businessflow-feature/SKILL.md) | Feature add/change/release/preview/deprecate with user-visible or commercial impact. Delegates to `../businessflow/.cursor/skills/sync-synamcps-feature/SKILL.md`. Internal refactors may be `not-applicable`. |
| [`save-syna-brain-memory`](../.cursor/skills/save-syna-brain-memory/SKILL.md) | Persist chat/design summaries to **user-syna-brain** (`knowledge_search` / `knowledge_save`). Default memory storage id is documented in the skill. |

MCP wiring for local agents: [`.cursor/mcp.json`](../.cursor/mcp.json) (syna-brain is typically enabled in the Cursor MCP UI / user config).

## Human and agent automation recipes

[`SKILLS.md`](../SKILLS.md) is the operator playbook for auth, tokens, MCP connection, and shell recipes.

- Live recipes: [`scripts/examples/`](../scripts/examples/) (bash; `--help` + `bash -n` for smoke).
- Deeper demos (not in smoke CI): [`examples/securebus/`](../examples/securebus/) (Python LangChain Chat / Attester / Executor).

**Maintenance rule** (from `SKILLS.md`): any PR that changes public REST API, `docs/openapi.yaml`, MCP tool names/schemas, auth modes, token scopes, or admin workflows must update `SKILLS.md` and relevant `scripts/examples/`.

## Local commands

| Command | Role |
|---------|------|
| `make compose-up` | Local stack |
| `make test` / `make integration-test` | Go tests |
| `make migrate-up` / `migrate-down` | DB migrations |
| `make seed-dev` | Dev seed |
| `make examples-smoke` | Syntax/help check for `scripts/examples/*.sh` |

## CI and PR checklist

| Workflow | Trigger | Check |
|----------|---------|--------|
| [`.github/workflows/examples.yml`](../.github/workflows/examples.yml) | Changes to `SKILLS.md`, `scripts/examples/**`, related workflow/template | `make examples-smoke` |
| [`.github/workflows/docker.yml`](../.github/workflows/docker.yml) | PRs and pushes to `main` / tags | Build (and publish on non-PR) container image |

PR template ([`.github/pull_request_template.md`](../.github/pull_request_template.md)) repeats the public API / examples checklist so reviewers catch missed `SKILLS.md` or example updates.

## End-to-end change loop

```mermaid
sequenceDiagram
  participant Dev as Developer_or_Agent
  participant Repo as SynaMCPs_repo
  participant Skill as Cursor_skill
  participant BF as businessflow
  participant Brain as syna_brain
  participant CI as GitHub_Actions

  Dev->>Repo: Implement feature or fix
  Dev->>Repo: Tests and docs in this repo
  alt User-visible behavior
    Dev->>Skill: sync-businessflow-feature
    Skill->>BF: Update feature and business artifacts
    BF-->>Dev: Landing / sales alignment
  else Internal only
    Dev-->>Dev: Mark businessflow not-applicable
  end
  opt Durable session knowledge
    Dev->>Skill: save-syna-brain-memory
    Skill->>Brain: knowledge_save summary
  end
  alt Public API or automation recipes
    Dev->>Repo: Update SKILLS.md and scripts/examples
  end
  Dev->>CI: Open PR
  CI->>Repo: examples-smoke when paths match
  CI->>Repo: docker build
```

1. Change code and tests here.
2. If user-visible: run businessflow sync (or document `not-applicable`).
3. If logic/UI knowledge should survive the chat: save to syna-brain.
4. If public API/MCP/admin automation changed: update `SKILLS.md` / examples.
5. Open PR; CI runs path-filtered example smoke and Docker build.

## Related docs

- [setup.md](setup.md) — local run, securebus sidecar and LangChain example pointers
- [api.md](api.md) — data object kinds and REST surface
- [securebus-envelope.md](securebus-envelope.md) — signed message and policy format
- [../SKILLS.md](../SKILLS.md) — MCP connection and automation recipes
