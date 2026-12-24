# @latexmk/deploy

The deployment bundler has two independent build paths:

- `runtime-bundle`: TeX Live packages, system fonts, compatibility fonts, and a non-root runtime. Rebuild when these inputs change.
- `bundle`: Go server binary on an existing runtime. Rebuild for server releases; this Dockerfile never runs `apt` or `tlmgr`.

Both support `--profile slim|full`. The slim profile retains the existing CJK, XeLaTeX, Biber, and LaTeX collection set; full retains the complete base distribution. Resource presets (`railway-serverless`, `lightsail-tokyo`, `railway`) are independent of the runtime profile.

Extra project macro packages and fonts can use [resource environments](../../docs/RESOURCES.md) instead of another runtime build. Bundles emit a separately bounded resource cache on the same persistent volume (or ephemeral tmpfs for serverless). Resource byte/file/preparation limits can be overridden through `--resource-cache-bytes`, `--max-resource-bytes`, `--resource-owner-bytes`, `--max-resource-files` and `--max-resource-prepares`. Administrator catalogs and independent publishing baselines are configured at service startup; no publishing platform is silently emulated by the slim/full choice.

## Preview application settings

Run `plan` with the same application settings you intend to use for `bundle`. It prints JSON and never invokes Docker or writes a bundle.

```sh
node packages/deploy/src/index.ts plan \
  --profile slim --preset railway --platform linux/amd64 \
  --resource-mode prepare --require-pinned-index true \
  --resource-archive-uploads true --resource-archive-downloads false
```

The generated `deployment-plan.json` has the same contents. `image` describes the built-in settings and their sources. `provider.variables` contains the environment map for a service restart and `provider.provenance` records the flag, preset or default behind each entry. `provider.secretVariables` contains names only. For an image-only deployment, apply the service variables, secrets, mounts, limits and shutdown grace period yourself. Railway does not load `.env.example` or the Compose file. See [image-only deployment and startup policy](../../docs/DEPLOYMENT.md#plan-an-image-only-deployment).

## Local builds

```sh
pnpm --filter @latexmk/deploy build
# Once per runtime change; this initial cold build still downloads TeX packages.
node packages/deploy/dist/index.js runtime-bundle \
  --profile slim --out dist/runtime-slim --build

# Repeat for server changes. Uses latexmk-runtime:slim-local by default.
node packages/deploy/dist/index.js bundle \
  --profile slim --auth token --out dist/app-slim --build
cd dist/app-slim
cp .env.example .env
# Replace secrets in .env, then:
docker compose up -d
```

Use `--force` to regenerate a non-empty bundle. Application and runtime contexts are separate: regenerating the application does not rebuild the runtime. Output paths must not overlap the selected application sources or the bundler's own source/templates/runtime directories, including aliases through symlinks. `--server-source DIR` and `--shared-source DIR` select application sources and their shared Go module. Both are included in the standalone build context. Runtime bundling requires no server source or Go toolchain.

## Publishing and PaaS deployment

Build runtimes outside Railway. The previous all-in-one Railway build was terminated by its 20-minute build limit during TeX installation; increasing the HTTP or health-check timeout cannot fix a build timeout. Only upload the application context to Railway, or deploy an already published application image.

For Railway, publish **linux/amd64** explicitly. An image built with defaults on Apple Silicon is arm64 and is not the Railway target. Prefer the native amd64 CI runner for runtime builds rather than emulation on a Mac.

For local GHCR publishing, authenticate Docker with a token that has `write:packages` (and `read:packages` for pulls), using `docker login ghcr.io --username YOUR_USER --password-stdin`. A normal `gh auth login` token may only have `repo` access; a successful registry token request does not prove push permission. The supplied Actions workflows use their own `GITHUB_TOKEN` with `packages: write`, so no personal publishing token is needed there. Make the runtime package public for unauthenticated PaaS pulls, or configure supported private-registry credentials. Do not put registry credentials in build arguments or bundle files.

```sh
node packages/deploy/dist/index.js runtime-bundle \
  --profile slim --out dist/runtime-slim --force \
  --tag registry.example.edu/latexmk-runtime:slim-r1 \
  --platform linux/amd64 --build --push \
  --cache-from type=registry,ref=registry.example.edu/latexmk-runtime:buildcache-slim \
  --cache-to type=registry,ref=registry.example.edu/latexmk-runtime:buildcache-slim,mode=max
```

Read `containerimage.digest` in the generated `build-metadata.json`, then use that immutable reference in the application bundle:

```sh
node packages/deploy/dist/index.js bundle \
  --profile slim --preset railway-serverless \
  --runtime-image 'registry.example.edu/latexmk-runtime@sha256:REPLACE_WITH_DIGEST' \
  --auth token --out dist/railway
```

The digest placeholder must be replaced with the actual published digest. The generated Dockerfile embeds the runtime reference, so Railway needs no additional Docker build arguments. Railway presets also emit `railway.json` with Dockerfile selection and a `/healthz` readiness check. The registry image must be accessible to the PaaS builder. Alternatively, build/push the application using the same `--build --push --tag --cache-from --cache-to` flags and deploy that image directly. `--save FILE` exports a locally loaded image and cannot be combined with `--push`. Multiple `--platform` targets require `--push`; their base images must support those architectures. CI currently publishes Linux amd64, matching the server deployment.

For an external database, add `--auth postgres --database postgres --external-database`; configure `DATABASE_URL` before starting the application. `--database pglite` is for local demonstrations and does not provide full PostgreSQL concurrency or TLS. See [operations](../../docs/OPERATIONS.md) for resource presets, persistent state, and timeout settings.

## Automatic image CI

`app-image.yml` runs on main when server/shared code, deployment templates, runtime inputs, or image workflow and verification scripts change. CLI-only changes run ordinary CI and use the separate CLI release workflow; they do not trigger application-image publication. The CLI is used to verify the image but is not included in it. To exercise CLI/server compatibility in containers after a CLI change, dispatch this workflow with `publish=false` as shown below.

For each selected profile it generates the runtime context, hashes its actual build inputs plus `linux/amd64`, and looks up `ghcr.io/OWNER/REPO-runtime:PROFILE-recipe-HASH`. A verified recipe is reused; a missing recipe is built and smoke-tested before the recipe tag is promoted. The application always receives the resulting immutable `image@sha256:...` reference, then runs realtime compilation tests with both the default database and PostgreSQL before its `PROFILE-COMMIT` tag is promoted.

No repository runtime variables or manual adoption step are required. Existing `LATEXMK_RUNTIME_SLIM` / `LATEXMK_RUNTIME_FULL` variables are ignored and may be deleted. The first run after migration creates recipe tags; old SHA-tagged runtime images are not assumed to have the matching recipe. Slim and full have separate recipes: changing only the slim package list does not rebuild the full runtime. The rendered Dockerfile captures the selected upstream lock pin; generated README and app-only Go/Docker CLI lock fields do not invalidate runtime reuse.

`runtime-image.yml` is a manual entry point for the same runtime selection and verification, without building the application. Both workflows serialize writes for each profile and registry destination, and upload font inventories and SHA-256 verification results. A failed verification cannot promote a recipe or application tag. Candidate tags are unique to a workflow attempt; they may remain in GHCR after a failed publishing run and are not release tags.

Runtime verification also exports the complete remote package index, its descriptor and checksum assertion. Before promotion, `scripts/runtime-image.mjs verify-index` checks the retained bytes against the selected repository/year and SHA-256, so an installed-only index or a foreign snapshot cannot pass as the cold-resolution artifact.

### Testing a feature branch in Actions

Manual dispatch defaults to `publish=false`. It builds into a disposable registry on the runner, and still tests exact image digests. This writes no GHCR images and creates no GitHub releases. Run the complete chain, including an explicit cache hit check, with:

```sh
gh workflow run app-image.yml --ref YOUR_BRANCH \
  -f profile=both -f publish=false -f verify-reuse=true
```

For runtime-only smoke tests:

```sh
gh workflow run runtime-image.yml --ref YOUR_BRANCH -f profile=both -f publish=false
```

The local registry disappears after each job, so recipe reuse across separate nonpublishing runs uses BuildKit's layer cache rather than a persistent recipe tag. `verify-reuse=true` checks recipe-tag reuse within the same job. Normal pushes to main publish to GHCR; manual publication requires `-f publish=true` explicitly. The ordinary `ci` workflow also runs on feature-branch pushes.

### Deliberate runtime rebuilds

Upstream base images remain pinned in `runtime/lock.json`; changing an upstream tag alone does not update this repository. Commit a new lock digest or runtime recipe to rebuild and adopt it automatically. To refresh OS packages without changing the recipe, dispatch `app-image.yml` with `-f force-runtime=true` (or `runtime-image.yml` with `-f force=true`) and `-f publish=true`. This bypasses runtime layer cache and replaces the recipe tag only after verification. Applications already published retain their exact runtime digest. When refreshing through the runtime-only workflow, dispatch the app workflow afterward to create an application using the refreshed digest.

Runtime and application builds use separate GHA cache scopes with `mode=max`. Registry caches are also supported by the CLI. External cache export requires a compatible Buildx builder (for example, the `docker-container` driver used by CI). Cache mounts accelerate repeated builds on the same builder; their contents are not automatically exported with ordinary layer caches. Go modules therefore live in their own exportable dependency layer, while the Go compiler uses a cache mount outside Railway presets. Railway presets omit that optional mount because Railway requires a service-specific cache ID. The module layer preserves dependency reuse even on a fresh CI builder. Railway cache persistence is not required to avoid TeX installation: the published runtime is the durable reuse boundary.

## Runtime updates and reproducibility

`runtime/lock.json` pins the upstream slim/full and Go images by digest, plus a TeX Live year and date-specific repository snapshot. Update these deliberately and together. The build rejects a base from a different TeX Live year. `--texlive-image` requires a digest; `--texlive-repository` can select another matching HTTPS snapshot. Change `texliveYear` in the lock when upgrading years.

Installed package revisions are recorded in `/usr/local/lib/latexmk/texlive.tlpdb`, with the repository URL and Debian package inventory beside it. Debian package repositories are not snapshot-pinned, so rebuilding a runtime can pick up OS fixes; the _published runtime digest_ is the exact reproducibility boundary. Never reuse a release tag to imply that rebuilt bytes are identical.

## Ordered package archive sources

Both bundle modes generate `texlive-resources/texlive-sources.json` and copy its contents into `/usr/local/lib/latexmk/` in the image. The application Dockerfile sets `LATEXMK_TEXLIVE_SOURCES_FILE` to the generated policy; this works when deploying the image directly to Railway, without importing `.env.example` or using Compose. Set that environment variable to another administrator-managed policy file to override the embedded one.

The default archive source order is UIB, TUNA, then USTC. Repeated `--texlive-archive-mirror` flags replace the defaults, preserve order, and remove duplicate URLs:

```sh
node packages/deploy/dist/index.js bundle \
  --profile slim --preset railway-serverless \
  --runtime-image 'registry.example.edu/latexmk-runtime@sha256:REPLACE_WITH_DIGEST' \
  --texlive-archive-mirror https://ctan.uib.no/systems/texlive/tlnet \
  --texlive-archive-mirror https://mirrors.tuna.tsinghua.edu.cn/CTAN/systems/texlive/tlnet \
  --out dist/railway
```

Each mirror must be an HTTPS repository base without credentials, query strings or fragments. The server requests the already resolved package revision and verifies its locked SHA-512 before admitting it to the archive cache. These are transport sources: they do not supply a rolling replacement package index or change the selected package versions. The source policy is recorded in `latexmk-deploy.json` / `runtime-lock.json`; its mirror list is separate from the compiler environment identity. Changing an isolated runner image still changes that baseline's image identity.

### Trusted snapshot index

The complete remote package index is distinct from the installed-package inventory. A new runtime build captures `tlmgr --repository SNAPSHOT dump-tlpdb --remote` from the selected date-pinned repository, checks its release metadata, and stores:

- `texlive-package-index.tlpdb`: the complete remote export, including archive checksums;
- `texlive-package-index.json`: versioned descriptor binding its SHA-256, repository and TeX Live year;
- `texlive-package-index.sha256`: build-time verification of the captured bytes.

Native `tlmgr dump-tlpdb --remote` output may start directly with `name 00texlive.config`, without a `location-url` preamble. Runtime capture adds the selected repository as a canonical preamble when absent; an existing conflicting preamble is rejected. Explicit imports preserve the original bytes and expected SHA-256, including headerless exports. Their descriptor supplies the administrator-asserted repository/year binding, which CI also verifies.

The server can use this immutable runtime artifact after a cold start. It checks the SHA-256 and snapshot binding before resolution. A generated application policy without an explicit index inherits the verified runtime index when present. When no index is available, the default policy permits remote index resolution. Use `--require-pinned-index true` to prohibit it. To also block server archive downloads, set `--resource-archive-downloads false`.

An administrator can import an existing trusted export into either bundle mode:

```sh
node packages/deploy/dist/index.js bundle \
  --texlive-package-index /trusted/snapshot-2026-09-09.tlpdb \
  --texlive-package-index-sha256 REPLACE_WITH_64_LOWERCASE_HEX_DIGITS \
  --out dist/app
```

The two flags must be used together. The bundler freezes the imported bytes and rejects a wrong hash, a conflicting `location-url` when present, a different release year, HTML, or an installed-only index lacking the remote metadata. The explicit import is an administrator trust decision: obtain the export and expected hash from the intended snapshot. A `location-url` preamble is optional and is never accepted as proof of provenance by itself. The generated descriptor binds the import to the repository/year selected in `runtime/lock.json` (or a runtime bundle's explicit `--texlive-repository`).

Archive fallback only covers managed runtime package additions. Runtime bootstrap still uses `tlmgr install` against the selected full snapshot because it installs collections and platform binaries as well. Supplying an index does not make bootstrap offline, and the archive mirror list does not permit runtime bootstrap to switch to a rolling repository. If the pinned snapshot is unavailable, use a trusted same-snapshot full repository or a previously published runtime. No Docker build or publication is performed merely by generating a context.

The font conversion stage adds Python/fontTools only to an intermediate image; the final runtime copies just the compatibility fonts. Editing the font script reuses the TeX installation stage. Slim installs Perl HTTPS support so `tlmgr` can reuse connections rather than start a fresh download connection for each package. The generated Compose tmpfs explicitly permits execution: the upstream packed Biber executable unpacks a Perl interpreter under `/tmp` and must execute it. The root filesystem remains read-only, with capabilities dropped. The build smoke test exercises every enabled engine, Chinese text, the Times New Roman compatibility family, and a Biber bibliography as the non-root user. Font loading tests also exercise body, code, CJK glyphs and OpenType math in XeLaTeX (both profiles) and LuaLaTeX (full). See [runtime fonts](../../docs/FONTS.md) for the baseline, verifiable inventories, substitutions and user font installation.

Managed package preparation also requires the system `xz` executable, supplied by `xz-utils` in the final runtime stage. This installation sits after the expensive TeX and font stages so tool fixes can reuse those layers. Runtime smoke constructs a local relocatable TeX Live package, checks the exact `xz --decompress --stdout` roundtrip, initializes a real `tlmgr` user tree, installs the archive with `--file`, verifies `kpsewhich` lookup, and compiles a document using its style. It also scans a known compatibility font with Fontconfig's `fc-scan` and requires a nonempty family field. This smoke uses the resource subprocess path `/usr/local/bin:/usr/bin:/bin`, uses no network, and runs as UID 10001.

## Measuring build performance

Use `--progress=plain` (the CLI default) and retain build logs/metadata. Measure:

1. A first runtime build: base pull, package installation, font generation, smoke test.
2. An application build against that runtime: Go dependency download, compilation, export.
3. A server-only change: runtime remains unchanged; no `tlmgr`/`apt` invocation.
4. An unchanged repeat: application build layers are cached.
5. A font-only change: the TeX installation layer is cached.

Interrupting the bundler forwards SIGINT/SIGTERM to Docker so the build child is cancelled as well. Script unit tests run directly with Node 24 type stripping; `pnpm --filter @latexmk/deploy test` never starts a real Docker build.

`--build` reports total elapsed seconds and writes Buildx metadata. Build-push Action job summaries provide CI build details. Measure registry upload/download separately; a large runtime still costs transfer time on an empty host even though package installation has been eliminated from the application path.
