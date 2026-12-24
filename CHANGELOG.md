# Changelog

All notable changes to latexmk are documented in this file. Entries follow the categories used by Keep a Changelog and use semantic version numbers.

## Version policy

- Versions use `MAJOR.MINOR.PATCH`; release candidates may append `-rc.N`.
- All workspace packages must share the same MAJOR version.
- While MAJOR is `0`, all packages must also share the same MINOR version. A new development release line therefore updates every package's MAJOR.MINOR.
- PATCH versions may be equal for a coordinated release, or differ when only one package or a narrow group changes. Unaffected packages do not need a patch bump. For example, CLI `0.3.1` may coexist with server, dashboard, deploy, and root workspace metadata at `0.3.0`; CLI `0.4.0` may not.
- Once MAJOR is stable (at least `1`), package MINOR and PATCH versions may advance independently. Incompatible public API changes require a coordinated MAJOR increase; compatible functionality increases MINOR, and compatible fixes increase PATCH.
- Before `1.0.0`, compatibility is not guaranteed. Prefer a shared MINOR bump for incompatible changes. A targeted security correction may ship as a package PATCH, but its compatibility impact and migration must be explicit.
- A component's package metadata, default executable version, and default client user-agent version must agree where those representations exist. Release build metadata must identify the component version being released; the root package version identifies the shared workspace line, not every independently patched component.
- Published versions are immutable: do not reuse the same package version for different released code. Multiple development commits may retain a version before publication; record changes after a release under Unreleased until assigning their next version.

## Entry and date conventions

- Use `## [MAJOR.MINOR.PATCH] - YYYY-MM-DD` for a shared release line.
- Use `## @latexmk/package [MAJOR.MINOR.PATCH] - YYYY-MM-DD` for a package-specific release, using its exact package name.
- Keep Unreleased first, followed by entries in reverse chronological order. A package-specific entry does not imply that every package has that version.
- For a tagged release, use its publication date; for an untagged historical version, use the version-bump commit's committer date. The initial version uses its first commit's date. These historical version entries do not assert that an untagged version was published.

## [Unreleased]

Planned for `0.6.0` across the workspace. See [#8](https://github.com/billstark001/latexmk/issues/8).

### Added

- Set resource preparation, client archive uploads, server archive downloads and pinned-index requirements independently. Use `existing` to reuse authorized ready environments without provisioning, or `disabled` to turn off managed environments.
- Inspect effective policy and portable versus checkpoint reuse through `meta` and `doctor`. The selected baseline determines engines and isolation. Deployment limits remain shared.
- Use `--resource-cache-storage temporary` for bounded client acquisition without a persistent archive cache.
- Preview image settings, provider variables, mounts and restart or rebuild requirements with `latexmk-deploy plan`. Application bundles include the same `deployment-plan.json`.

### Changed

- Drain on SIGTERM or SIGINT. Stop new admissions and revisions while allowing accepted work, lease renewal, reads and cleanup until the drain deadline. Cancel unfinished jobs explicitly at the cutoff.
- Keep protocol 2 and existing lock identities. Admission errors include machine-readable states, codes and retryability.

### Fixed

- Honor `workspace: "fresh"` with `auxiliary.server: "reuse"` on isolated sessions using the same portable cache as native sessions and ordinary jobs. Choose this combination with `--realtime --workspace fresh --server-cache reuse`. Full workspace checkpoints still require an isolated runner.

## [0.5.2] - 2026-12-25

This release updates the workspace, CLI, server and deploy packages.

### Added

- Use [conditional output names](docs/NAMING.md#conditional-names) in PDF exports, ZIP packages and local previews. Each branch can emit quoted text or a variable with its own format, such as `{git.dirty ? "-d" | ""}` or `{git.dirty ? datetime:compact | git.commitTime:compact}`.
- Capture project-local Git changes and the HEAD committer timestamp with the configured naming scope and time zone. Untracked CLI state and unchanged, verified exports do not mark a project dirty.

### Changed

- Log each isolated compile attempt's transport, execution, validation and cleanup timings. Skip the extra forced container removal after a successful attached Docker run.

### Fixed

- Bundle IANA time zone data in the standalone CLI so naming templates work on Windows without a Go installation or `ZONEINFO`.
- Allow Windows projects and the CLI resource cache to use different drives or UNC shares. Keep the configured cache location and exclude in-project caches from uploads.

## [0.5.1] - 2026-11-26

### Added

- Try administrator-configured TeX Live archive mirrors in order while preserving locked revisions and SHA-512 checksums. Deployment bundles embed the source policy and capture or import a separately verified full snapshot package index for cold resource resolution.
- Advertise `resourceArchiveUploads` and provide owner-authorized missing-archive negotiation and idempotent verified package uploads without changing environment or resource lock identities.
- Cache public package archives in the CLI user cache, share verified bytes across projects, upload only archives missing on capable servers, and expose cache information/pruning and local Git exclude management. Select `auto`, strict `client`, or `server` acquisition through CLI/configuration/environment settings.
- Report typed resource acquisition failures with bounded stage/source/attempt diagnostics, request-correlated download logs and separate retry/failover decisions. Keep existing API error strings and CLI JSON envelopes compatible.

### Fixed

- Distinguish upstream HTML, byte limits, checksum failures, archive identity errors, installation failures and local storage errors instead of reporting them all as resource HTTP 400 failures. Preserve valid shared archives when a stricter caller's byte limit rejects them.
- Accept native headerless `tlmgr dump-tlpdb --remote` exports while retaining exact imported hashes, snapshot binding and conflict checks.
- Install the system `xz` dependency required by managed package validation. Exercise real offline package installation, lookup, style compilation and font scanning in runtime smoke tests.
- Separate active resource-tree leases from archive/manifest retention references so concurrent archive negotiation does not block preparation. Clean interrupted staged cache writes on restart.
- Create filesystem lock inodes atomically under contention, including concurrent Go `os.Root` callers on macOS.

## [0.5.0] - 2026-11-23

### Added

- Declare TeX Live, local file/font and registered server resources; resolve and lock immutable environments, prefetch verified package archives, and reuse prepared resource trees across jobs. Bind compilation, dependency history and realtime sessions to the selected environment, with separate owner authorization and cache quotas.
- Export named publications with explicit bundle/provided/omit resource policies, license-file preservation, explainable member plans and verification evidence. Target verification builds bibliography/index files and the exact final package against a registered baseline without borrowing working resources.
- Add resource limits to deployment presets, resource/target compatibility tests, and resource and publication guidance to the remote compilation skill.
- Opt into source ZIP permission preservation through publication `preservePermissions` or `pack --preserve-permissions`, with per-member policy reports and captured POSIX rwx bits for eligible project and local resource files; the default remains normalized `0644`.
- Add explicitly enabled realtime CLI stage timing and correlated server execution timing. Provide a manually triggered performance workflow with raw samples, percentile summaries, submission/execution counts and immutable build/image provenance; fixed debounce behavior remains unchanged.
- Diagnose realtime reuse against the selected target, resource baseline and server limits, with actionable human and JSON doctor reports that do not prepare resources or create sessions.

### Changed

- Stop CLI-only changes from triggering automatic application-image publication. Keep ordinary CI and CLI releases independent; manual nonpublishing image workflows remain available for CLI/server integration checks.
- Parse Go command options through urfave/cli, removing handwritten parsers and repeated credential/publication scans. Preserve public spellings and ordered overrides; accept explicit boolean values, stop at the first syntax error, and classify compile/cache configuration errors with exit status `2`.
- Align all workspace packages, executable defaults, deployment defaults and the CLI user agent on the coordinated `0.5.0` release line.
- Preserve bounded HTTP status, request ID, retry delay and service diagnostics in compile failures, including invalid successful responses, while keeping local output errors distinct and omitting raw gateway bodies and credentials.

### Fixed

- Keep doctor path selection consistent across symbolic links, check the selected engine on metadata-only servers, and return structured JSON for configuration and service failures.
- Include failed materialization, result packaging and early completion persistence in server stage timings; verify retry and no-op client attempt correlation.
- Keep benchmark checkpoints outside measured windows, validate build and revision provenance, retain partial results and distinguish unknown execution counts from zero after missing logs or abnormal shutdown.
- Fail performance CI on pipeline errors or incomplete raw evidence instead of accepting a successful log-writing process as a successful benchmark.
- Preserve measured zero-duration timing fields and capture large test output without pipe-capacity deadlocks on Windows.
- Build watch control targets from concrete configuration paths and dynamically discover resource paths through one observer for ordinary watch and realtime reloads.

## @latexmk/cli [0.4.3] - 2026-10-22

### Added

- Build and publish Windows amd64/arm64 CLI executables, with SHA-256 checksums and a PowerShell 5.1/7 installer supporting release/local installation, custom profiles, repeatable registration and uninstall. Test CLI/shared code and both PowerShell editions on native Windows x64 and ARM64 before release publishing.

### Fixed

- Store Windows local auxiliary caches in `.latexmk-cache/auxiliary/` instead of the reserved device name `aux`, and use the same directory for cache cleanup. Keep the existing macOS/Linux cache location.
- Make Windows validation independent of Unix permission errors, invalid-path stat behavior and the system ANSI code page. Wait for the installed CLI process tree before removing installer fixtures.
- End the realtime diagnostic-retry test after recovery and follow-up events instead of relying on a 300 ms wall-clock budget that can expire during snapshot setup on Windows ARM64.
- Give the continuous-edit watcher test time for filesystem setup under load while keeping its watchdog shorter than the debounce interval, and wait for its writer to stop before cleaning up fixtures.
- Build the CLI with an `.exe` suffix on Windows, preserve portable slash-separated SyncTeX source mappings, and apply credential/configuration hard-deny rules without regard to Windows path casing. Isolate cleanup-plan test caches and account for platform-specific permissions, symlink privileges and directory names.
- Keep Unicode registration paths readable in Windows PowerShell 5.1 when an existing profile uses ANSI or BOM-less UTF-8, escape typographic single quotes, and deduplicate profile path aliases before updating them. Detect native ARM64 from machine-scoped environment when an emulated x64 shell reports AMD64. Pin and verify Windows CI toolchain architectures and PowerShell editions.

## @latexmk/cli [0.4.2] - 2026-10-22

### Added

- Add explicit PDF/ZIP naming templates with typed `{variable[:format]}` placeholders, Git hash prefixes, time presets and Go layouts. Preview names offline with `name render`; choose invocation/build scope and optional persistent `pdfRetention.keepLast`. The independent template package uses fasttemplate without CLI or filesystem dependencies, and managed exports are excluded from later source selection.
- Document installation of the portable `latexmk-compile` agent skill with the Skills CLI, and update its naming, retention and packing guidance.

### Fixed

- Validate PDF/ZIP output names consistently before build or directory side effects, keeping plain text rendering unchanged. Release realtime name reservations on no-op/rejected/superseded revisions, reload export history during selection, and protect current/other-group files by identity during retention. Reuse safefs for checked cleanup with replacement recovery and stage export history before PDF/ZIP publication.

## @latexmk/shared [0.4.2] - 2026-10-22

### Added

- Extend safefs with portable output-name validation, checked destination/directory inspection, nonblocking process locks and checksum-verified removal with replacement recovery. Keep export-history ownership and retention policy in the CLI.

## @latexmk/cli [0.4.1] - 2026-10-11

### Added

- Configure watch/realtime timing through `watch.interval`, `watch.debounce` and `watch.maxWait`, including environment and CLI overrides. Defaults are 500 ms, 500 ms and 2.5 seconds; maxWait independently bounds continuous saves.
- Add deterministic `pack --mode default|arxiv`, immutable source captures, credential-free previews and optional cold verification. arXiv packs include verified generated bibliography, index, glossary and nomenclature files.

### Fixed

- Follow registered engines' graphics suffix order and preserve exact engine names, scoped graphics settings and explicit CLI engine selections.
- Scan comments and inline verbatim literals in one pass without letting literal percent signs hide later dependencies. Reuse and fuzz literal glob escaping.
- Confine and bound policy, manifest and dependency-cache reads; publish caches atomically, support opaque long engine keys and cache nested ignore matchers. Preserve nested anchors, CRLF/blank rules, literal directory names and whitespace in discovered Git roots. Explanations reject directories and special files.
- Hash actual bounded source streams and verify captured manifest bytes during upload. Preserve captured source identity during pack merging and honor cancellation even for empty captures or ZIPs, retaining prior output.
- Verify full result gzip trailers and enforce duplicate-member, aggregate and UTF-8-repaired log budgets across downloads, logs and diagnostics.
- Bound SyncTeX expansion and transformed output while streaming record rewrites; preserve unrelated records and newline layout. Handle bounded SSE events using LF, CRLF or CR, including immediate delivery on quiet CR-terminated streams.
- Atomically publish concurrent project IDs and confine cleanup-plan I/O to the user cache root. Verify downloaded artifacts through one opened root, retaining old output on failure; preserve legacy uppercase outputs and diagnostics.
- Reject unusable Bearer tokens, malformed URL boundaries, empty credential flags, null/oversized JSON and case-variant credential-policy bypasses. Bound actual dotenv/value-file reads while supporting regular-file secret symlinks.
- Filter all human terminal output through lint-enforced helpers, validate shared job-list bounds, retain missing-file recovery's historical byte watermark and report unsuccessful realtime session closure.
- Keep validated watcher timing internal and declare directly imported fsnotify as a direct dependency; dependency versions remain unchanged.

### Changed

- Realtime clients explicitly renew `POST /v1/sessions/:id/lease` during uploads and downloads. Reads, subscriptions and heartbeats no longer renew sessions; upgrade CLI and server together. There is no older-server renewal fallback.
- Unregistered engines fail explicitly; trusted custom engines register shared driver behavior. Existing built-ins and engine-name strings remain supported.
- Align default executable and HTTP user-agent versions with `@latexmk/cli`.

## @latexmk/server [0.4.1] - 2026-10-11

### Added

- Return generated `.nls` nomenclature files as compilation artifacts.

### Fixed

- Validate complete upload/result gzip envelopes, declared artifact digests, negative limits and overflow-prone upload, queue, inode, worker-duration, checkpoint and serialized-cache budgets before reading or mutating state.
- Reject null/trailing JSON, unusable static/bootstrap credentials, duplicate Authorization headers, malformed origins and invalid/repeated job-list limits. Support bounded regular-file secret symlinks and cover authentication modes/roles.
- Make realtime subscription release idempotent and prevent revision-burst integer overflow. Compare compile options directly and reject duplicate current paths in auxiliary-cache compatibility checks.
- Preserve original archives and storage accounting when expired-auxiliary pruning encounters corrupt gzip trailers. Bound missing-file regex work and normalize at most 32 distinct, untrusted project-relative paths.
- Honor caller deadlines for the initial PostgreSQL handshake, reject Unicode display-name controls and order equal-timestamp jobs deterministically.
- Require successful, deduplicated toolchain version probes with bounded startup concurrency. Include stderr in combined streamed process output and keep empty process writes from falsely marking output truncated.
- Parse decimal byte units exactly with bounded standard-library big numbers, rejecting nonfinite, overflowing and sub-byte settings. Validate isolated runner settings consistently through `Config.Validate`.

### Changed

- Only explicit lease renewal or admission of a new revision keeps a realtime session alive. Upgrade CLI/server together to retain continuous sessions.
- Align default executable and application Dockerfile versions with `@latexmk/server`.

## @latexmk/shared [0.4.1] - 2026-10-11

### Added

- Introduce the concurrent engine driver registry for compiler options, graphics suffix order and toolchain probes without a closed engine-name enum. Trusted drivers use exact registered names; profiles/DSL remain deferred in [issue #6](https://github.com/billstark001/latexmk/issues/6).
- Share bounded JSON decoding and complete gzip-trailer validation, including bounded zero padding, between CLI/server consumers.
- Share Bearer-token validation, case-insensitive artifact classification and default/maximum job-list limits.
- Add atomic exclusive staged publication and staged chmod through an opened filesystem root; validate explicitly selected regular secret files by descriptor.

### Changed

- Clarify registry concurrency and ownership contracts. Expand regression/fuzz coverage for JSON, filesystem publication, envelopes and credential boundaries.

## @latexmk/deploy [0.4.1] - 2026-10-11

### Added

- Select verified slim/full runtime images automatically by recipe hash and pass immutable digests to application builds; remove repository runtime variables and the variable-adoption script.
- Rebuild missing or changed recipes, verify runtimes before promoting cache tags, and verify application E2E compilation before promoting application tags.
- Support complete feature-branch image tests in a disposable local registry, explicit cache-hit checks, and deliberate runtime refreshes without layer cache.

### Fixed

- Reject forced output replacement through symlinked source ancestors, including deployment recipes and server/shared sources.
- Use Node's standard argument parser, preserve repeated cache flags and explicit preset overrides, and reject empty/multiline or invalid resource values before replacing output.
- Align the deploy command's version with its package metadata and embed the server component version in generated application builds.

- Update the lint parser dependencies to read Go 1.27.2 export data, fixing typecheck failures in Actions that did not occur with Go 1.27.1 locally.

### Changed

- Reconcile CLI, API, configuration, deployment, operations and security guides with current behavior. Document focused fuzz/benchmark checks and add opt-in Docker checks for real engines, packing, caches and lease expiry without changing runtime recipes.

## [0.4.0] - 2026-10-07

### Added

- Add revisioned realtime sessions with coalesced pending work, idempotent creation/submission, replayable SSE and verified PDF/SyncTeX preview generations.
- Add optional successful build checkpoints restored in disposable, resource-limited workers from digest-pinned application images.
- Record compilation stage timings and verify slim/full images with real TeX, Biber, CLI preview/watch flows, PostgreSQL outages and crash recovery.

### Fixed

- Bound completion, closure and expiry persistence; recover deferred terminal transitions without holding global admission or occupying compiler workers.
- Retry diagnostic/publication retrieval, expose final cache accounting consistently, and keep result expiry independent of mutable session state.
- Cancel realtime operations when configuration, credentials or upload policies change.
- Account for staged storage correctly and return native job history in creation order.

### Changed

- Recommend realtime for continuous previews while retaining watch.
- Consolidate protocol and filesystem primitives in the shared Go module, along with captured sources, observation, missing-file recovery and storage publication.
- Reduce save discovery, source copying and transport compression costs while retaining complete content verification, source quotas and disposable execution boundaries.
- Preserve the prior verified checkpoint after compiler errors/cancellation under its original expiry and compatibility rules; discard invalid state with bounded cold retry.
- Coordinate all workspace packages and executable defaults at `0.4.0`. The private worker protocol is version 2 and requires a matching controller/worker image.

### Security

- Document the broader full-checkpoint and Docker-controller trust boundaries. Same-UID source permissions protect against accidental writes rather than enforcing a read-only ownership or mount boundary.

## @latexmk/cli [0.3.3] - 2026-10-03

### Added

- Allow `latexmk`, `latexmk compile`, `latexmk watch`, and `latexmk files` to use the sole configured build target when no entry or `--target` is given.
- Add `defaultTarget` to select the default when multiple targets are configured. If none is set, list the available targets and require an explicit selection.

### Fixed

- Reject a configured target named `all`, which conflicts with `--target all`, and reject an empty `--target` value instead of selecting the implicit target.

### Changed

- Bump only `@latexmk/cli`, its default executable version, and its HTTP user-agent to `0.3.3`; other workspace package versions are unchanged.

## @latexmk/cli [0.3.2] - 2026-09-11

### Added

- Register dependency syntax and resolution rules declaratively, including biblatex data models, styles and language mappings; forwarded package/class options; local class/package inheritance; optional inputs; and imported subprojects (issue #2).
- Discover local font faces and font configuration files, external plot data, local SVG assets and checked-in figure exports. Respect scoped graphics paths and extension order, and distinguish generated file contents from uploads.
- Cover structured multiline options, comments, literal unbraced inputs, conditional branches, filtering and project boundaries with regression fixtures. Add opt-in remote compiler checks for cold, cached and edited inputs.

### Fixed

- Include local `.dbx` files referenced by multiline `biblatex` options on the first discovery run, and follow their recognized transitive dependencies.
- Bound recursive discovery and asset parsing, preserve upload-policy filtering, and derive missing-file retry extensions from registered dependency rules.
- Stop treating unrelated cached or explicit files as proof that dynamic references are resolved. This intentional correction makes `auto` reject such unresolved references even when previous runs succeeded. Migrate computed inputs to `manifest` with a reviewed, complete `includeFiles` list; manifest selection includes the entry and explicit files without adding static or cached dependencies. See [dependency selection](docs/DEPENDENCIES.md).

### Changed

- Bump `@latexmk/cli`, its default executable version and HTTP user-agent to `0.3.2`; other workspace package versions are unchanged.

## @latexmk/deploy [0.3.2] - 2026-09-11

### Added

- Expand both runtime profiles with portable code and academic fonts, including DejaVu Sans Mono, Liberation, Inconsolata, Carlito, Caladea and Noto CJK. Publish per-image font inventories and hashes, and check text and mathematics font loading in XeLaTeX and LuaLaTeX. Document commercial-font alternatives and installation of authorized user fonts (issue #3).

## @latexmk/deploy [0.3.1] - 2026-09-11

### Fixed

- Omit the optional Go build-cache mount in Railway presets, which require a service-specific cache ID, while preserving the reusable Go module layer. Committed on 2026-09-10 at 14:52:19 +09:00 (`55b04d8`), after the `v0.3.0` release.

## @latexmk/cli [0.3.1] - 2026-09-11

### Added

- Declare server addresses through literal values, named environment variables, or local text files using a consistent source-object format.
- Accept a server string, source object, or mixed array of strings and objects. Normalize all forms to an ordered object array in Go and generated JSON, including `latexmk init`.
- Try server candidates in order, skipping unset variables, missing files, and whitespace-only values. Report exhaustion clearly and reject malformed declarations, unreadable files, and invalid file contents.
- Document source precedence, relative paths, empty-value behavior, and migration; add regression coverage for normalization, fallback, credentials, and errors.

### Security

- Prohibit hardcoded JSON tokens, including empty strings and literal-value objects, without exposing credentials in errors. Replace them with `{"env":"TOKEN_VARIABLE"}`, `{"file":"token.txt"}`, or legacy `tokenFile`. This intentional compatibility change also applies when the token is overridden or authentication is disabled; see [configuration migration](docs/CONFIGURATION.md#migration).
- Preserve lazy credential resolution and exclude explicitly declared credential files from uploads before authentication.

### Changed

- Bump only `@latexmk/cli`, its default executable version, and its default HTTP user-agent version to `0.3.1`. Server, dashboard, and root workspace metadata remain at `0.3.0`.
- Resolve [issue #1](https://github.com/billstark001/latexmk/issues/1).

## [0.3.0] - 2026-09-10

Version bump: `3bf24d2` at 11:25:11 +09:00. The published `v0.3.0` release includes subsequent commits through `d3cf826` at 14:02:53 +09:00; it was published at 14:04:46 +09:00.

### Added

- Persist isolated CLI project identities and provide previewed cleanup plans for remote project data, with atomic server-side application of approved plans.
- Reuse portable compilation auxiliary caches, with CLI controls for cache selection and cleanup.
- Configure local auxiliary output/cache retention independently from server artifact retention and compilation-cache reuse.
- Load dotenv connection settings without executing shell code; support lazy credentials, default project/user token files, build targets, output paths, and inline upload glob patterns.
- Install standalone CLI release binaries with SHA-256 verification and managed shell registration on macOS and Linux, including local-build installation.
- Publish TeX runtime and application images through separate pipelines; build application bundles from pinned runtime images and automate runtime variable updates.

### Changed

- Upgrade development requirements to Go 1.27, Node.js 24, and pnpm 12, and adopt the shared Go and JavaScript formatting, linting, and type-checking toolchains.
- Centralize server filesystem and process operations.
- Reorganize installation, configuration, dependency selection, auxiliary policy, deployment, development, API, and compilation-skill documentation.

### Fixed

- Harden authentication and compilation-worker lifecycle handling.
- Strengthen project isolation, safe file selection, credential-file exclusions, output exports, and cleanup safeguards.

## [0.2.0] - 2026-07-23

Version bump: `82b0554` at 19:22:58 +09:00. Changes authored on July 17–18 were incorporated into this history on July 23; no `v0.2.0` release tag exists on this main lineage.

### Added

- Resolve user configuration and token files, select safe project roots, and preview upload manifests.
- Respect Git ignore rules and discover LaTeX dependencies statically, with recorder-input caching, explicit manifests, and bounded missing-file retries.
- Watch dependency changes and recompile affected projects.
- Provide agent-oriented job commands, detached compilation, bounded log and artifact retrieval, and structured log diagnostics.

### Fixed

- Bind queued jobs to immutable source snapshots and make worker state transitions atomic.
- Update selected-dependency regression tests for the current client API.

### Security

- Harden LuaLaTeX execution and project upload boundaries.

## [0.1.0] - 2026-07-17

Initial package version in `52685b3` at 03:08:18 +09:00, followed by deployment bundling (`60a74b1`, 03:09:06) and compilation-skill/install guidance (`a338808`, 03:15:02). No release tag exists for this version on this main lineage.

### Added

- Introduce the Go CLI and remote compilation server, source archive transfer, isolated compilation jobs, result downloads, and metadata endpoints.
- Add authentication, PostgreSQL-backed storage, project/snapshot management, and a Preact dashboard.
- Provide slim and full TeX deployment bundles and container templates.
- Include basic and CJK example documents, API/operations/security guides, automated tests, CI, and an end-to-end compilation script.
- Add the remote compilation skill and CLI PATH installation guidance.
