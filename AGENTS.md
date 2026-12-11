# aether — Agent Instructions

aether is a Go CLI that runs a data-transfer pipeline for MII Data Use Projects.
It imports FHIR data (from TORCH, a local directory, or an HTTP URL), pseudonymizes
it via the DIMP service, validates it, flattens it to CSV via the fhir-flattener
service, and sends it to a DSF transfer server. Job state lives on the filesystem
under `jobs/<job-id>/`.

## Commands

- Build: `make build` (or `go build -o bin/aether cmd/aether/main.go`)
- All tests: `make test`
- Unit tests: `make test-unit` — integration: `make test-integration` — contract: `make test-contract`
- Single test: `go test -run TestName ./tests/unit/...`
- Coverage: `make coverage` (writes coverage.html)
- Mutation testing: `make mutation` — see "Mutation testing" below
- Format: `make fmt`; import ordering: `golangci-lint fmt ./...`
- Lint: `make lint` (golangci-lint), `make vet`
- Docs lint: `make lint-docs` (Vale, same gate as CI)
- Run: `aether pipeline start <config.yaml> <input>` / `status <job-id>` / `continue <job-id>`

## Project Structure

```
cmd/           # CLI entry points (Cobra commands)
internal/
  lib/         # Shared utilities (compression, validation, retry, logging)
  models/      # Data structures (job, step, config, transitions)
  pipeline/    # Step execution (import, dimp, validation, wait, flattening, send)
  services/    # External-service clients and state management
config/        # Example configuration (aether.example.yaml)
docs/          # VitePress documentation site
tests/         # unit/, integration/, contract/, compat/
jobs/          # Runtime job data (not committed)
```

Pipeline step names: `torch`, `local_import`, `http_import`, `dimp`, `validation`,
`wait`, `flattening`, `send` (see `internal/models/step.go`).

## Code Style

- Follow standard Go conventions (gofmt, Effective Go).
- Import ordering (enforced by gci): standard library → external → internal
  (`github.com/medizininformatik-initiative/aether`), separated by blank lines.
  Auto-fix with `golangci-lint fmt ./...`.
- Wrap errors with context: `fmt.Errorf("context: %w", err)`.
- Tests use testify (`assert`, `require`).
- A new unit test file goes into the directory of its package, with the package
  name `<pkg>_test`. Use the package name `<pkg>` only when the test needs a name
  that is not exported. Do not add new tests to `tests/unit`. Do not move the
  existing tests. `tests/integration`, `tests/contract` and `tests/compat` stay
  as they are. `make test-unit`, `make coverage`, `make mutation` and
  `make mutation-diff` count tests beside their package.
- Use typed constants for domain values (`StepName`, `StepStatus`, `ErrorType`).
- Validate state transitions with `CanTransitionTo()` methods.
- Comments describe current behavior, not history. Do not reference issue numbers,
  regressions, or "previously" in code or test comments.
- Keep comments minimal. Comment only what the code cannot say itself (the WHY).
  Delete comments that restate the code.
- Write all prose in ASD-STE100 Simplified Technical English: comments, docstrings,
  commit messages, PR titles and descriptions, and issue text.

## Mutation testing

A surviving mutant is a change of the source code that no test detects.
`make mutation` finds them with gremlins. Install the tool first:

```
go install github.com/go-gremlins/gremlins/cmd/gremlins@v0.6.0
```

- `make mutation` tests every mutant in `internal/` (default `PKG=./internal`).
- `make mutation PKG=./internal/ui` tests one directory. `PKG` is a directory,
  not a Go package pattern: gremlins finds no mutants in `./internal/...`.
- `make mutation-diff` tests only the lines that differ from `MUTATION_REF`
  (default `origin/main`). If no Go source file in `PKG` differs, it stops at
  once with success. Test files do not count.
- If gremlins finds no mutants, the run fails.
- The run fails when the test efficacy is not above `threshold.efficacy` in
  `.gremlins.yaml`. Efficacy is killed mutants divided by killed plus lived
  mutants. In diff mode, a run passes when no mutant on the changed lines has a
  test result, for example after a change to a comment.
- The report goes to `mutation-report.json`.

CI runs `make mutation-diff` on each pull request that changes a Go source file
in `internal/`. `MUTATION_REF` is the base branch of the pull request.

The settings are in `.gremlins.yaml`. Integration mode is necessary, because the
tests are in `tests/`, outside the package under test. In integration mode,
gremlins runs the complete test suite for each mutant. To make this faster,
`scripts/mutation.sh` puts a `go` wrapper (`scripts/mutationgo`) first on the
`PATH` of gremlins:

- For the coverage step, the wrapper runs each test alone and records which
  lines each test covers.
- For each mutant, the wrapper runs only the tests that cover the mutated line.
- If the wrapper cannot find these tests, the mutant runs the complete suite.
  If a test fails when it runs alone, every mutant runs the complete suite.

A run of one package can still take minutes. Give the run a directory with
`PKG` and let it complete in the background.

gremlins copies the full module for each worker. The copies go to
`~/.cache/mutants-tmp`, because `/tmp` is a small tmpfs on some machines.
`MUTATION_TMPDIR` changes that directory.

## Configuration Changes

When you add a configuration option:

1. Add the field to the struct in `internal/models/config.go` with `yaml`, `json`,
   and `mapstructure` tags (e.g. `` `yaml:"field_name" json:"field_name" mapstructure:"field_name"` ``).
2. Set its default in `models.DefaultConfig()`. `LoadConfig` starts from the
   defaults and overlays only keys present in the YAML file.
3. Add a loading test in `tests/unit/config_loading_test.go`.

Every config key is also overridable via environment variables with the `AETHER_`
prefix (e.g. `services.torch.base_url` → `AETHER_SERVICES_TORCH_BASE_URL`).

## Workflow

- Develop test-first: write one failing test, add the minimal code to pass it,
  repeat. Do not write all tests first and then all code.
- Branch naming: `<issue-number>-<short-title>` (e.g. `614-add-agent-instructions`).
- Commits: Conventional Commits (`feat:`, `fix:`, `chore:`, …) with `--signoff`.
- Pull requests: do not include a "Test plan" section in the description.
- Docs: the VitePress build fails on dead links; run `make lint-docs` before
  committing documentation changes.
