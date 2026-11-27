# QWEN.md

## Project instructions

The primary project instructions are maintained in [`CLAUDE.md`](./CLAUDE.md).

**Read `CLAUDE.md` before making changes.** It is the source of truth for:

- Project architecture and conventions.
- Backend Go and frontend React/TypeScript patterns.
- API contracts, database migrations and code generation.
- Authorization, ownership and security requirements.
- Testing strategy and regression prevention.
- Development commands and project-specific pitfalls.

Do not duplicate or redefine rules from `CLAUDE.md`. If instructions conflict, follow `CLAUDE.md`.

## Working rules

1. Inspect the relevant code before modifying it. Follow existing project patterns.
2. Read only the ADRs, recipes and documentation relevant to the current task.
3. For non-trivial changes, identify affected modules and potential regressions before implementation.
4. Implement the complete feature across backend, frontend, database and API contract where applicable.
5. Write or update tests together with the implementation.
6. Run the relevant tests, linting and code generation commands.
7. Review the complete `git diff` before finishing.
8. For non-trivial features, use the `quality-reviewer` subagent when available.
9. Do not claim that tests passed unless they were actually executed.
10. Never modify generated files manually when they can be regenerated.

## Context and token efficiency

- Do not read the entire repository unless the task genuinely requires it.
- Do not load all ADRs or documentation by default. Start with relevant files.
- Avoid rereading files already available in the current context.
- Prefer targeted searches and small file excerpts over dumping large files.
- Keep command output concise; inspect full logs only when troubleshooting.
- Do not repeat project architecture in every prompt. Refer to `CLAUDE.md`.
- Do not run AI reviews after every small edit. Review completed logical features.
- Preserve existing behavior unless a change is explicitly requested.
- Ask for clarification when a requirement is ambiguous and cannot be safely inferred.
- One feature per session; use `/clear` between unrelated tasks and `/compact` before the context runs out (auto-compaction re-reads files and is expensive).
- Do not re-read a file after Edit/Write — the tools confirm success and the harness tracks state.
- Batch independent tool calls; prefer targeted greps and line ranges over whole-file reads.
- Run targeted tests during iteration (`go test ./internal/modules/<name>/... -run TestX` from `backend/`); the full `make test lint` + integration/E2E chain once before finishing.

## Completion report

At the end of each task, briefly report:

- What was implemented.
- Which files or modules were changed.
- Which tests and checks were actually executed.
- Their results.
- Any unresolved issues or regression risks.
