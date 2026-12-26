# Obelo

A fully self-hosted media server (server + management web app + client-facing API). See `CONTEXT.md` for the domain glossary and `docs/adr/` for architectural decisions.

## Build artifacts

Never check in `internal/webui/dist/index.html` with real build output. It is a committed placeholder only. The local web build overwrites it with hashed asset references; before committing any code, restore the placeholder:

```
git checkout internal/webui/dist/index.html
git diff --quiet internal/webui/dist/index.html || echo "STILL DIRTY — do not commit"
```

**Nothing enforces this at commit time, and it silently rotted once.** The two guards want
*opposite* things — `make check-bundle` fails unless the bundle is REAL (a release must not ship
the placeholder), while this rule wants the committed file to be the PLACEHOLDER — and only the
release side is automated. Between 2026-07 and 2026-08-08 the committed `index.html` was real
Vite output referencing `/assets/index-ijKWYbjt.js`, an asset that had long since stopped
existing and was never committed (`.gitignore` ignores all of `dist/*`; `index.html` is tracked
only because it was force-added). So a fresh clone built with plain `go build` served a blank
page requesting two 404s, and `check-bundle` reported success the whole time, because it only
looks for the `obelo-spa-placeholder` marker and real output never contains it.

Verify both directions after touching this file: with the placeholder committed
`go run ./internal/webui/cmd/checkbundle` must exit **1**, and after `make web` it must exit
**0**. If the committed file ever references a hashed asset, it is wrong by construction.

## Agent skills

### Issue tracker

Issues and PRDs live as local markdown under `.scratch/<feature-slug>/` (solo project; the GitHub remote `goozakdev/obelo-server` hosts code only, not issues). External PRs are not a triage surface. See `docs/agents/issue-tracker.md`.

### Triage labels

Canonical label vocabulary, unchanged: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix` — recorded as a `Status:` line in each issue file. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `CONTEXT.md` + `docs/adr/` at the repo root. See `docs/agents/domain.md`.

<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:cdcea925 -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for durable project facts — not per-tool memory files, which fragment across accounts; keep per-operator preferences in your harness's own memory

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md for details and anti-patterns.

## Agent Context Profiles

The managed Beads block is task-tracking guidance, not permission to override repository, user, or orchestrator instructions.

- **Conservative (default)**: Use `bd` for task tracking. Do not run git commits, git pushes, or Dolt remote sync unless explicitly asked. At handoff, report changed files, validation, and suggested next commands.
- **Minimal**: Keep tool instruction files as pointers to `bd prime`; use the same conservative git policy unless active instructions say otherwise.
- **Team-maintainer**: Only when the repository explicitly opts in, agents may close beads, run quality gates, commit, and push as part of session close. A current "do not commit" or "do not push" instruction still wins.

## Session Completion

This protocol applies when ending a Beads implementation workflow. It is subordinate to explicit user, repository, and orchestrator instructions.

1. **File issues for remaining work** - Create beads for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **Handle git/sync by active profile**:
   ```bash
   # Conservative/minimal/default: report status and proposed commands; wait for approval.
   git status

   # Team-maintainer opt-in only, unless current instructions forbid it:
   git pull --rebase
   git push
   git status
   ```
5. **Hand off** - Summarize changes, validation, issue status, and any blocked sync/commit/push step

**Critical rules:**
- Explicit user or orchestrator instructions override this Beads block.
- Do not commit or push without clear authority from the active profile or the current user request.
- If a required sync or push is blocked, stop and report the exact command and error.
<!-- END BEADS INTEGRATION -->
