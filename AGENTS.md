# pi-docscan AGENTS.md

## Source of truth

- [`docs/specification.md`](docs/specification.md) is the product and technical
  contract. If the implementation and the spec disagree, that is a bug in one
  of them — resolve it with a spec change in a PR, never by quietly diverging.
- The spec's **Decisions** section holds the choices that are expensive to
  reverse (Go; Wayland under cage; Gio with two libc builds; shell-out to
  `scanimage`/`tesseract`; YAML config + SQLite state + env secrets; one PDF
  per job). Do not relitigate them in code or issues without a spec PR first.

## Roadmap & tracking — everything lives in GitHub issues

- Open features, bugs, triage, and verification work are **GitHub issues**,
  ordered via **milestones** (`M0 — Foundation`, `M1 — Capture & pipeline`,
  `M2 — Destinations`, `M3 — Panel`, `M4 — Appliance & quality`) and filtered
  by area labels (`foundation`, `scan`, `process`, `destinations`, `ui`,
  `appliance`, `quality`).
- Do **not** track work in local files, TODO lists, or the README — open an
  issue. The spec is the design contract, not a backlog: do not add tracking
  items to it; design changes go through a spec PR, and the resulting work
  gets an issue.
- Reference the governing spec section in every issue body. Nothing is
  "Shipped" until it is merged, covered to the spec's test bars, and the issue
  is closed with the PR link.

## PR workflow

- Always create a **feature branch** from `main`, push it, and open a PR with
  `gh pr create`. **Never push directly to `main`.**
- Merge with **rebase merge only** (`gh pr merge --rebase --delete-branch`).
  No merge commits, no squash, unless the user explicitly asks. Prefer linear
  history on `main`.
- Use **Conventional Commit** prefixes (`feat:`, `fix:`, `docs:`, `ci:`, …).
  PR titles become changelog entries — keep them descriptive.
- When a PR conflicts, rebase the **branch** onto `main`, resolve, force-push
  with `--force-with-lease`, then rebase-merge. After rebasing, run the **full**
  test suite — conflicts can silently drop declarations that code on both
  sides used.

## Docs obligation

Any operator- or user-facing change — config keys, panel wording, init-script
behavior, install paths, destination options — ships its docs update (spec
and/or README) in the **same PR**. A merged-but-undocumented change stays an
open issue with the `documentation` label.

## Secrets

- **Never commit secrets.** No real or realistic-looking tokens, passwords, or
  keys anywhere — including docs, examples, tests, comments, or commit
  messages. Use clearly fake placeholders. Patterns like GitHub `ghp_…` or
  paperless-looking tokens trigger secret scanning even in documentation.
- On the appliance, secrets live only in `/etc/docscan/environment` (mode
  `0600`, loaded via `EnvironmentFile`/OpenRC conf). Config YAML references
  **names** of environment variables, never values. Never log secret values,
  file contents, or HTTP headers that contain them (spec § Security).

## Subagents

- Use subagents **frequently** for large jobs to keep the main session's
  context manageable (exploration, research, review, parallel work units).
- The limit is on **concurrency**: never run more than **2 subagents
  simultaneously**. For larger workloads, process in sequential batches of
  ≤2 — launch the next batch only when the current one finishes.
- **CoderAgent rule**: any time a CoderAgent is used, shell commands are
  disallowed — do not attempt to invoke shell commands or shell access
  with CoderAgent and inform CoderAgent subagents of this limitation.

## Current status

M0 Foundation, M1 Capture & pipeline, M2 Destinations, and M3 Panel are
merged: config load/validation/startup checks, scanner discovery and capture,
OCR, deskew/sharpen/PDF assembly, jobs and spool (SQLite state, retry
backoff, history), all three destination types — paperless-ngx API v10 with
task-id idempotency, path with atomic queue-not-fail writes, and pure-Go
SFTP with pinned host keys — on the shared title/filename template and
queue-vs-terminal delivery contract, and the 800×480 Gio panel (Ready /
Working / Check / Sent, Settings, queue retry/discard, shipped font only,
`internal/ui` as the single cgo boundary, SIGTERM-clean shutdown). Remaining:
M4 Appliance & quality (services, build matrix, test bars, `--once`). Open
hardening issues: the `dest/path` mountpoint statfs guard (#32) and the
unmerged per-page OCR fallback (#39).
