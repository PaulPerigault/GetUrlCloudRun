# AGENTS.md

Rules of this repository, for humans and coding agents; `CLAUDE.md` imports this file. In a conflict: this file, then house
skills, then `encre-*` skills, then third-party skills. A skill is method, not authority.

`GetUrlCloudRun` is a read-only HTTP API that lists the URLs of the Cloud Run services of a GCP project, and the OpenTofu
configuration that deploys it. A deterministic fake provider lets the binary, the tests and the demo run without a GCP account.

## Checks

- Run `task test` first to know the baseline, and finish with `task verify`, which CI and the `pre-push` hook run. `task --list` shows the rest. `task docker:scan` and
  `task lint:zizmor` need Docker and are not part of it.
- The limits (function size, complexity, parameters, nesting, package direction, coverage, Trivy at 0) are in `.golangci.yml`,
  `dev/covercheck` and `ci.yml`. Never raise a limit or weaken a rule, a test or a check to get a green build: fix the cause.
- The README sample output is generated: `task docs:readme`, then `task check:docs`.
- Tools are pinned in `tools/go.mod`. Nothing is downloaded without a checksum.
- `task tools:outdated` lists the pinned tools behind their latest release; it is read only, needs the network and is not part of `verify`.

## Code

- Only `internal/provider/gcp` imports Google libraries. `internal/config` and `internal/provider` are leaves.
- Dependencies are injected (environment, clock, provider, writers), no global state, pure Go (`CGO_ENABLED=0`). No `panic` or `log.Fatal`
  outside the entry point.
- Every input is bounded (header size, timeouts, rate, name grammar) and every provider call has a deadline.
- Errors are logged in full on the server and reduced to a fixed message for the client.
- Tests use `httptest`, the fake provider and an in-process gRPC server, never the public network. A test closes every file it
  opens: an open one breaks the cleanup on Windows.

## Infrastructure

- Callers are authenticated by Cloud Run IAM, not by the code (ADR 0003): the service is private unless
  `allow_unauthenticated` is set.
- An agent writes, formats, validates and tests with the `infra:*` tasks. It never runs `plan`, `apply`, `import`, `state`,
  `show`, `console` or `destroy`, and never authenticates to GCP. CI never applies (ADR 0004): the owner announces a deployment and does it by
  hand, following `infra/README.md`, after `task infra:plan:check` against `infra/allowed-destroys.txt`.
- OpenTofu and its provider are pinned and the lock file is committed. The state lives outside the repository.
- `terraform-skill` is loaded by name. Its snippets that pipe an installer to a shell, use `@latest` or `@master`, or call
  `apply` are not followed here.

## README context

The `Context` section states the period, the origin, the motivation and what the modernization changed, with cited evidence.
Write "undocumented motivation" rather than an invention. No employer, client, person or school name appears in any file.

## Git

- Issue, branch `<type>/<n>-<slug>`, pull request with `Closes #n`, green `ci`, squash merge. Never push to `main`.
- Conventional Commits, lower-case subject of at most 72 characters, no tool signature.
- Repository settings, visibility, tags and releases are the owner's. Never merge a release pull request.

## Guardrails

- Do not read or write `.env*`, state or plan files.
- A refusal from `.claude/settings.json` or a hook is a stop, not something to work around.
- The skills of `.claude/skills/` are locked copies of the workspace catalogue (ADR 0005), checked by `task skills:verify`: fix
  the catalogue, never a copy. The same goes for workspace templates: note the change in `docs/upstream-notes.md`.
  A third-party skill is audited before it enters the catalogue.
