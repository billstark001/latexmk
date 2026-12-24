# Deployment and operation

## Deployment

Build a slim XeLaTeX/CJK context for an existing PostgreSQL service:

```sh
pnpm --filter @latexmk/deploy build
node packages/deploy/dist/index.js bundle \
  --profile slim \
  --preset railway \
  --auth postgres --database postgres --external-database \
  --out dist/paas-slim
```

The supplied low-cost resource presets are:

| Preset               | State storage        | Queue / retention policy                                      |
| -------------------- | -------------------- | ------------------------------------------------------------- |
| `railway-serverless` | ephemeral tmpfs      | 1 compiler, 2 queued jobs, results 24 h, snapshots/blobs 48 h |
| `lightsail-tokyo`    | 3 GiB named volume   | 1 compiler, 12 queued jobs, seven-day cache retention         |
| `railway`            | 512 MiB named volume | 1 compiler, 5 queued jobs, 72-hour cache retention            |

Use `--profile full` for the full TeX Live image. The bundler writes `.env.example`, `compose.yaml`, `deployment-plan.json` and `latexmk-deploy.json`. For Compose, copy the example to `.env` and replace all secret placeholders. `--external-database` selects an already provisioned private PostgreSQL service.

Build the runtime once before building an application image:

```sh
node packages/deploy/dist/index.js runtime-bundle \
  --profile slim --out dist/runtime-slim --build
```

Then build and export the application image:

```sh
node packages/deploy/dist/index.js bundle \
  --profile slim \
  --auth token \
  --out dist/paas-slim \
  --tag registry.example.edu/latexmk:0.6.0 \
  --build \
  --save dist/latexmk-0.6.0.tar
```

For production, publish the runtime and pass its immutable reference as `--runtime-image registry/name@sha256:...` when bundling the application. Server-only builds no longer install TeX. See the [deployment guide](../packages/deploy/README.md) for the two CI paths, fixed TeX snapshots, and external build caches.

Application bundles embed an ordered TeX Live archive source policy. The generated defaults try UIB, TUNA and USTC; repeat `--texlive-archive-mirror HTTPS_BASE` to replace that list in the requested order. Every downloaded archive must match the already resolved revision and SHA-512. Archive mirrors are independent of the authoritative fixed snapshot index and do not upgrade dependencies.

New runtimes also retain a complete, hashed remote snapshot index separately from their installed-package inventory, allowing cold resource resolution without another index download. To capture an administrator-supplied same-snapshot export, pass `--texlive-package-index FILE` and `--texlive-package-index-sha256 HASH` to either bundle mode. The generated policy and imported artifacts are copied into the image, not just written to `.env.example`. `LATEXMK_TEXLIVE_SOURCES_FILE` selects an administrator override. See [ordered package sources and trusted indexes](../packages/deploy/README.md#ordered-package-archive-sources) for validation, inheritance and runtime-bootstrap limits.

## Plan an image-only deployment

Preview the application's settings before creating a bundle. This example lets clients upload verified archives, requires a local pinned index and prevents the server from downloading package archives.

```sh
node packages/deploy/dist/index.js plan \
  --profile slim --preset railway --platform linux/amd64 \
  --auth postgres --database postgres --external-database \
  --resource-mode prepare --resource-archive-uploads true \
  --resource-archive-downloads false --require-pinned-index true \
  --shutdown-timeout 30s
```

`plan` prints deterministic JSON. It reads the runtime lock and validates any explicitly imported index locally. It makes no provider requests, runs no builds and writes no files. For the same settings, `bundle` writes the same JSON to `deployment-plan.json`. The plan describes the requested configuration. Confirm the settings of a running deployment through `GET /v1/meta`.

An image-only service on Railway or another provider does not read `.env.example` or Compose. Apply these steps to the service.

1. Check `image.environment` for the runtime defaults, including the port, image profile, engines and source policy file. The platform may supply its own `PORT`. Changing the image profile, pinned runtime or embedded sources requires rebuilding the relevant image. An operator can also mount a trusted policy file and select it with `LATEXMK_TEXLIVE_SOURCES_FILE` at startup.
2. Apply `provider.variables` to reproduce the bundle's server settings. These values override image defaults. For example, an explicit `--engines` belongs in the service variables. Empty entries for the registry file and CORS can stay unset unless you use those features. Preserve any operator-managed overrides and mount any referenced files. Use `provider.provenance` to distinguish flags, presets and defaults. The server reads these settings at startup, so restart after changes.
3. Supply `provider.secretVariables` through the provider's secret store. The plan lists names only. Token mode needs `LATEXMK_API_TOKEN`. PostgreSQL mode needs `DATABASE_URL` and `LATEXMK_BOOTSTRAP_TOKEN`, with a separately provisioned database. The application image includes no database sidecar.
4. Reproduce `provider.mounts` and the memory, process and security settings in `provider`. The service needs writable, executable `/tmp` for workspaces and Biber. Persistent presets expect `/var/lib/latexmk` writable by UID/GID 10001, including the independently budgeted `environments` subdirectory. The state budgets in the table above do not allocate storage. Size the volume for both budgets and temporary growth. The serverless preset loses state when its instance is replaced.
5. Set the termination grace period to at least `provider.stopGracePeriod`. Compose uses this value automatically. It rounds the server's drain deadline up to whole seconds and allows another five seconds for exit. Increase the grace period too if you override `LATEXMK_SHUTDOWN_TIMEOUT`.

## Startup policy and limits

| Bundler option | Server variable | Default | Effect |
| --- | --- | --- | --- |
| `--resource-mode` | `LATEXMK_RESOURCE_MODE` | `prepare` | Choose `prepare`, `existing` or `disabled` |
| `--resource-archive-uploads` | `LATEXMK_RESOURCE_ARCHIVE_UPLOADS` | `true` | Permit authorized client package archive uploads |
| `--resource-archive-downloads` | `LATEXMK_RESOURCE_ARCHIVE_DOWNLOADS` | `true` | Permit server package archive downloads |
| `--require-pinned-index` | `LATEXMK_REQUIRE_PINNED_INDEX` | `false` | Require a verified local index for package resolution |
| `--max-realtime-sessions` | `LATEXMK_MAX_REALTIME_SESSIONS` | `16` | Set to `0` to disable realtime |
| `--max-compile-cache-bytes` | `LATEXMK_MAX_COMPILE_CACHE_BYTES` | `16MiB` | Set to `0` to disable server compiler cache reuse |
| `--compile-cache-retention` | `LATEXMK_COMPILE_CACHE_RETENTION` | `24h` | Positive retention duration |
| `--shutdown-timeout` | `LATEXMK_SHUTDOWN_TIMEOUT` | `15s` | Positive drain deadline |

`prepare` allows new environments. Its upload and download switches are independent. With server downloads disabled, verified cached and permitted client-uploaded archives still work. Set `--require-pinned-index true` as well to prevent remote package index resolution. A required index must be present in the deployed image or supplied by the operator. Client archive storage belongs to the CLI and is configured separately.

To switch to `existing`, first prepare the environments, retain the same storage and ownership configuration, then restart. Authorized callers can reuse ready environments. Re-preparing a ready environment is a no-op. `disabled` turns off resource environments. Both modes block new provisioning regardless of the archive flags. Both modes suspend resource retention. Returning to `prepare` resumes collection of expired environments and archives. A fresh instance with an empty cache has nothing to reuse.

Resource byte and count limits must stay positive in every mode. The resource cache and owner budgets must each cover at least one environment. Realtime and compiler cache limits are shared across baselines. Controller defaults alone do not determine whether a selected runner can restore a full workspace. Check [realtime capabilities](REALTIME.md) for the selected baseline.

## Server modes

### `none`

Only for an intentionally isolated local development instance. It is not the bundler default and cannot be used with a deployment preset.

```sh
LATEXMK_AUTH_MODE=none
```

### `token`

One shared Bearer token without a database. This is the secure default. Static and bootstrap tokens require at least 24 characters and cannot contain whitespace or control characters. Generate a separate random value for each deployment. `LATEXMK_API_TOKEN_FILE` can select a regular secret file instead of an environment token; symlinked secret mounts are supported, and reads are limited to 64 KiB.

```sh
LATEXMK_AUTH_MODE=token
LATEXMK_API_TOKEN="$(openssl rand -hex 32)"
```

### `postgres`

PostgreSQL stores users and API tokens; a bootstrap token provides initial administration.

```sh
LATEXMK_AUTH_MODE=postgres
LATEXMK_DATABASE_MODE=postgres
DATABASE_URL='postgres://latexmk:password@postgres:5432/latexmk?sslmode=require'
LATEXMK_BOOTSTRAP_TOKEN="$(openssl rand -hex 32)"
```

Administration endpoints are `GET/POST /v1/admin/users`, `PATCH /v1/admin/users/{id}`, and `POST /v1/admin/users/{id}/tokens`. A plaintext API token is returned only once, in its creation response.

### PGlite development database

PGlite socket uses the PostgreSQL protocol, so the Go server needs no alternate store implementation. It provides neither TLS nor production concurrency.

```sh
npm install -g @electric-sql/pglite-socket
pglite-server --db=.latexmk-pglite --host=127.0.0.1 --port=5432

LATEXMK_AUTH_MODE=postgres \
LATEXMK_DATABASE_MODE=pglite \
DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/postgres?sslmode=disable' \
LATEXMK_BOOTSTRAP_TOKEN="$(openssl rand -hex 32)" \
./packages/server/dist/latexmk-server
```

The bundler supports `--auth postgres --database pglite` for local/demo Compose only. The default database mode uses full PostgreSQL.

## Incremental uploads, jobs, and retention

The CLI creates the same validated project manifest as the legacy archive path, addresses every file by SHA-256, asks the server for missing hashes, uploads only changed content, and commits a project snapshot to a bounded queue. Each job runs in a separate workspace. Result archives are available through the job API. The synchronous `POST /v1/compile` endpoint is disabled by default and can be temporarily enabled with `LATEXMK_ENABLE_LEGACY_COMPILE=true` for v1 clients.

Each project receives a random identity stored in `.latexmk-cache/project-id`, avoiding collisions when unrelated projects share the same container mount path. Concurrent CLI processes publish one complete ID atomically; this requires filesystem support for hard links. Run `latexmk cache ignore` in Git projects. `--legacy-project-id` exists only to clean data created by older path-derived identities. Remote deletion always uses a preview, a short-lived local plan that contains no credentials, and a server-validated digest.

`LATEXMK_STATE_DIR` defaults to `/tmp/latexmk-state`; container bundles normally use `/var/lib/latexmk`. `LATEXMK_MAX_STATE_BYTES` is a hard combined source-cache, result-archive and compiler-cache limit, including realtime checkpoints. A periodic sweeper expires results, snapshots, and unreferenced blobs according to TTL settings while preserving data referenced by a live upload, current project snapshot, queued/running job snapshot or realtime session. Session/checkpoint ownership is process-local; restarts require cold sessions. See [realtime deployment](REALTIME.md#runner-configuration). The state directory never stores plaintext API tokens.

Byte limits accept positive integer byte counts or decimal values with case-insensitive `KB`, `MB`, `GB` (powers of 1000) and `KiB`, `MiB`, `GiB` (powers of 1024). For example, `1.5MiB` is 1,572,864 bytes. Fractional byte remainders are truncated after exact decimal scaling; values below one byte, nonfinite numbers and overflow are rejected. Feature-specific documented zero values, such as `LATEXMK_MAX_COMPILE_CACHE_BYTES=0`, disable that feature.

Compiler-cache and runner workspace limits also reserve space for derived archive budgets. Values that overflow those budgets are rejected during configuration validation, before the server starts. Queue dispatch and runner entry counts also reject overflow. Isolated runners require a compile timeout of at least 1 ms.

## Dashboard

```sh
pnpm --filter @latexmk/dashboard dev
```

The development server proxies `/v1` to the local server. The console can use a different API URL and Bearer token, displays jobs and capabilities, downloads results, and manages users/tokens in administrator mode. Compilation remains submitted through the safe local CLI.

## Metadata

`GET /v1/meta` returns the protocol, server version, commit, build date, image profile, engines, resource and cache-retention limits, shell-escape/workspace/ rc-file policies, toolchain versions, and Go/OS/architecture information. Each compile result also contains `serverVersion` and `imageProfile`.

See [runtime fonts](FONTS.md) for font coverage, per-image inventories and custom fonts.
