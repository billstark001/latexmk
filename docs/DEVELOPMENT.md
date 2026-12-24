# Development

## Development checks

The repository uses golangci-lint for Go analysis and formatting (`goimports` and `golines`, 120 columns), Oxlint for JavaScript/TypeScript analysis, and Oxfmt for formatting. Both TypeScript packages use strict type checking. The standard tools run directly. The Go `forbidigo` rule also requires human terminal output in `packages/cli/cmd/latexmk` to use the terminal helpers, which remove control characters from server and filename text. Structured JSON output continues through `json.Encoder`; the helpers and tests are exempt.

```sh
pnpm format          # Apply formatting across the repository
pnpm format:check    # Check formatting without writing files
pnpm lint           # Go analysis and JS/TS lint, including type-aware rules
pnpm typecheck      # TypeScript checking without emitting build output
pnpm test
pnpm --filter @latexmk/cli --filter @latexmk/server --filter @latexmk/shared test:race
pnpm build
```

Configuration lives in `.golangci.yml`, `.oxlintrc.json`, and `.oxfmtrc.json`. Go tools are pinned in the isolated `tools/go.mod` module and invoked through `go tool`; the first invocation downloads and builds them automatically. They do not change the CLI or server dependency graph. Go modules and CI use Go 1.27; CI runs the same commands shown above.

`devEngines.packageManager` accepts any pnpm 12 release, with no minor-version pin in the manifest. The lockfile records the resolved package manager and JS dependencies for reproducible installs. To update all workspace JS dependencies with npm-check-updates and refresh the lockfile, run `pnpm deps:update` and then the checks above.

## Go modules and engine behavior

CLI, server and shared are separate Go modules in `go.work`; CLI/server use a local `replace` for shared. Directly imported packages belong in direct `require` entries. Run `GOWORK=off go mod tidy` in the module being changed, and use `go mod tidy -diff` there to check it without writing. Do not add analysis/formatting tools to application modules; keep them in `tools/go.mod`.

Compiler-specific code belongs in the shared `engine.Driver` registry rather than repeated engine-name switches. Keep configuration/protocol names as strings. See [driver registration](ENGINES.md#driver-interface-and-registration).

Go argument syntax belongs to `urfave/cli/v3`. Shared `argv.Options` records explicit overrides in input order, then applies them to resolved configuration defaults. Declare public spellings in the library's schema and use its parsed arguments and `IsSet` metadata; do not add token pre-scans, alias rewriters, or a second parser for credential or publication options. Local commands that do not read configuration should call `argv.Parse` directly.

`cmd/latexmk/testdata/argv_compat.json` captures 217 accepted/rejected argument cases and normalized option changes from commit `6d46e77`, before the parser migration. `TestDefinedArgvBehaviorMatchesBeforeLibraryMigration` compares the current schemas to those recorded outcomes without keeping the old parser in production or tests. The corpus covers compile options and TeX spellings, ordering, literal values, publication/name arguments, jobs, result commands, and remote cleanup. Dedicated tests cover the deliberate grammar extensions and the corrected value/terminator boundaries described in [command-line syntax](CONFIGURATION.md#command-line-syntax). The server entry point separately checks its fixed internal worker protocol, decimal limits, and exit statuses.

## Focused edge-case checks

`packages/cli/internal/naming` parses variables, escaped braces and [restricted conditionals](NAMING.md#conditional-names) before passing internal tags to fasttemplate. It has no dependencies on CLI configuration, Git, the clock or the filesystem. `Variables()` includes both branches for static inspection. `RenderFunc` resolves only the boolean condition and the selected operand. Variables use `Value.Format`, and the output check covers every expanded fragment, including quoted strings.

`cmd/latexmk/naming.go` binds names to invocations and revisions and manages temporary reservations. `naming_git.go` captures the commit, reads its committer time by hash and checks the status report against the same HEAD. Regression tests use real Git repositories to exercise nested project roots, staged and untracked changes, time zones, conditional PDF and ZIP names, and edits to generated archives.

`internal/exporthistory` records successful exports and verifies untracked candidates by path, size and checksum. It reuses shared `safefs` for checked directory reads, portable output validation, bounded files, atomic staging, advisory process locks (`Root.TryLock`) and conditional verified removal (`Root.RemoveVerified`); it contains no platform-specific filesystem code. ZIP staging exposes its checksum before publication so history can be prepared before replacing the ZIP. Unit tests cover case aliases, modified/non-regular exports, cleanup replacement races, unwritable history and filename rejection before server contact. Realtime integration tests delay an older result until newer input is submitted, retry a failed revision commit, and check that no-op reconciliations do not capture names.

Fuzz tests exercise naming templates, dependency command scanning, literal glob escaping, result archive decoding, SSE framing, bounded JSON and exact resource-unit parsing. Run one target at a time with a bounded duration, for example:

```sh
go -C packages/cli test ./internal/naming -run '^$' -fuzz '^FuzzTemplateGrammar$' -fuzztime=3m
go -C packages/cli test ./internal/dependency -run '^$' -fuzz '^FuzzScanInvocations$' -fuzztime=3m
go -C packages/cli test ./internal/client -run '^$' -fuzz '^FuzzSessionEventFraming$' -fuzztime=3m
go -C packages/server test ./internal/resultarchive -run '^$' -fuzz '^FuzzDecode$' -fuzztime=3m
go -C packages/cli test ./internal/dependency -run '^$' -fuzz '^FuzzExactPattern$' -fuzztime=3m
go -C packages/shared test ./jsonutil -run '^$' -fuzz '^FuzzDecodeBoundedEnvelope$' -fuzztime=3m
go -C packages/server test ./internal/config -run '^$' -fuzz '^FuzzParseByteSize$' -fuzztime=3m
```

Benchmarks beside the tests measure nested ignore evaluation, missing-file log extraction and SyncTeX rewriting. Compare them with `go test -bench . -benchmem` in the relevant package; timing depends on the host and fixture.

## Local integration checks

The manual `realtime-diagnostics` workflow compares fixed debounce and workspace policies using one runner/image. Its offline tests run in `pnpm test` and exercise event joins, percentile/count calculations, partial-failure artifacts and cleanup with mocked Docker/PDF commands. Run them directly with `python3 -m unittest discover -s scripts -p realtime_diagnostics_test.py` (or set `PYTHONDONTWRITEBYTECODE=1` to suppress Python caches). Actual measurements require the deliberately dispatched CI job or an explicitly authorized Docker environment; ordinary unit checks do not start containers. See [measurement boundaries and artifacts](REALTIME.md#stage-timing-and-controlled-measurements).

The resource protocol can be exercised across the actual native CLI and server with a deterministic compiler fixture, without installing TeX or pulling an image:

```sh
pnpm --filter @latexmk/cli --filter @latexmk/server build
python3 scripts/resources-e2e.py \
  --cli packages/cli/dist/latexmk \
  --server-binary packages/server/dist/latexmk-server
```

This checks resource lock/fetch, blob transfer, repeated warm compilation, font-content invalidation, source ZIP/font/license capture, and failure when an omitted font would otherwise be borrowed from the working environment. The fixture uses temporary projects, an isolated configuration directory and a localhost development server; it removes all temporary files and starts no Docker containers. It verifies protocol composition and isolation, not actual TeX rendering or equivalence to arXiv. Resource unit tests separately cover archive checksums, expansion limits, private catalog authorization, worker transport, independent source/cache quotas, and target-only final verification.

Standard unit checks do not require local TeX or Docker. Optional engine tests require Python 3, Docker, and a **prebuilt local image** containing latexmk, pdfLaTeX, XeLaTeX, BibTeX, makeindex and the fonts/packages used by the fixture. Supply a Linux controller binary matching the image architecture and a host CLI. For an arm64 image, for example:

```sh
pnpm --filter @latexmk/cli build
mkdir -p dist/engine-e2e
(cd packages/server && GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -o ../../dist/engine-e2e/latexmk-server ./cmd/server)
python3 scripts/engine-e2e.py --image LOCAL_TEX_IMAGE \
  --controller-binary dist/engine-e2e/latexmk-server \
  --cli packages/cli/dist/latexmk
```

Use `GOARCH=amd64` for an amd64 image. The script never pulls or builds an image, reads deployment credentials, or changes slim/full recipes. It creates a private read-only container with temporary state and no mounted Docker socket, then removes that container and its temporary projects on success or failure. The image remains under the operator's control.

It checks pdfLaTeX and XeLaTeX graphics order, nested entries, BibTeX, indexes, cache invalidation/reuse, SyncTeX, job names, errors, default/arXiv packing and unpacked recompilation. Short leases verify graceful close and expiration after a killed CLI. The separate [isolated-runner checks](REALTIME.md#reproducible-local-checks) exercise checkpoint reuse, worker cancellation and database recovery; they require a pre-pulled, digest-pinned application image and optionally PostgreSQL.

## CLI releases

The [CLI release workflow](../.github/workflows/cli-release.yml) runs on `v*` tag pushes. Use a version tag such as `v0.6.0` on a tested commit; tags containing a hyphen are published as prereleases and are not selected by the installer's default `latest` mode. Update package versions as part of preparing a release.

The workflow tests the CLI and installer, cross-compiles CGO-free Linux/macOS/Windows binaries for amd64/arm64, embeds version/commit/build metadata, and generates SHA-256 checksums for every binary and both installers. Windows assets have an `.exe` suffix. The reusable [Windows checks](../.github/workflows/cli-windows.yml) explicitly select and verify native Go/Node architectures on x64 and ARM64, run CLI/shared tests, build `dist/latexmk.exe` with the package build script, and test installation and exe invocation under PowerShell 7 and Windows PowerShell 5.1. The installer steps assert the shell version, so a fallback shell cannot silently replace 5.1 coverage. Both ordinary CI and release publishing use these checks; publishing waits for Windows checks to pass. It uploads all assets to a draft release before publishing. Only the publishing job has repository write permission. Reruns can replace assets on a mutable release; immutable releases require a new tag.

The installer accepts local builds without a release. Its tests use isolated home directories and mocked downloads, checking update/uninstall, shell quoting, dotfile symlinks, checksum failure and PATH idempotency without changing your rc:

```sh
bash -n scripts/install-cli.sh
node --test scripts/install-cli.test.mjs
```

CI also runs the Bash installer tests on Linux and macOS, with Bash, zsh and sh available. The standalone PowerShell tests require no Pester or network and use temporary profiles instead of the user's real profile or registry. They cover UTF-16 profiles, ANSI/UTF-8 BOM handling for Unicode paths, straight/typographic quotes, profile aliases, locked executables, architecture selection and failed downloads/checksums:

```powershell
pwsh -NoProfile -File scripts/install-cli.test.ps1
# On Windows, also test the built native exe:
pwsh -NoProfile -File scripts/install-cli.test.ps1 -Binary packages/cli/dist/latexmk.exe
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/install-cli.test.ps1 -Binary packages/cli/dist/latexmk.exe
```

PowerShell 7 can exercise installer logic on macOS and Linux. On Windows the installed exe also renders an IANA time zone with no external zone database and selects files with the default archive cache on a separate drive. The test assigns a temporary drive letter with `subst.exe` and removes the mapping on exit. The CLI's package build chooses `dist/latexmk.exe` on Windows and `dist/latexmk` elsewhere. Server/Docker workflows remain Linux-based.
