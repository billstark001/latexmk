# Operations guide

## Deployment presets

The deployment bundler can emit resource settings tuned for the usual small deployment shapes. Use a preset with a secure authentication mode; an external PostgreSQL service is supported without bundling a database container.

```sh
node packages/deploy/dist/index.js bundle \
  --profile slim \
  --preset railway-serverless \
  --auth postgres --database postgres --external-database \
  --out dist/railway-serverless
```

| Preset | Intended use | Compile / queue | State cache | Retention |
| --- | --- | --: | --: | --: |
| `railway-serverless` | Short-lived Railway instance, low-to-medium use | 1 / 2 | 256 MiB tmpfs | results 24 h; snapshots/blobs 48 h |
| `lightsail-tokyo` | Always-on 2 GiB Lightsail instance in Tokyo | 1 / 12 | 3 GiB volume | 7 days |
| `railway` | Always-on Railway service | 1 / 5 | 512 MiB volume | 72 h |

All three presets keep a single compiler running at a time. This is deliberate: XeLaTeX, Biber, TikZ, large images, and CJK fonts can transiently consume far more memory and temporary disk than a small instance has available. Raise concurrency only after measuring the largest real document on the selected image and instance size.

The server still enforces `LATEXMK_MAX_STATE_BYTES` synchronously. The periodic sweeper bounds normal cache growth: result archives expire first, project snapshots expire next, and blobs are deleted only when no live upload, current project snapshot, queued/running job snapshot or realtime session refers to them. Session checkpoints count toward the same state quota. A result whose retention period has elapsed remains in job history but can no longer be downloaded.

Database migration adds immutable snapshot fields to queued jobs. Historical finished jobs from older versions remain readable. An old `queued` or `running` job without a stored manifest is marked failed during startup and must be submitted again; the server never substitutes the current project version.

For Railway Serverless, the state directory is deliberately in `/tmp`; cache reuse lasts only for the running instance. For Lightsail and always-on Railway, the generated Compose configuration uses a named volume. A volume is helpful for repeated work on one paper, but it is not a database backup.

Package archives and prepared resource environments have a separate quota under `STATE_DIR/environments`, excluded from source/result accounting. Presets bound this cache independently: serverless uses 64 MiB total / 8 MiB per environment, Lightsail 512 MiB / 64 MiB, and always-on Railway 128 MiB / 16 MiB. All presets prepare at most one environment at a time. Override these with bundler `--resource-cache-bytes`, `--max-resource-bytes`, `--resource-owner-bytes`, `--max-resource-files` and `--max-resource-prepares`, or edit the generated environment file. Size the filesystem and tmpfs for both caches, active workspaces and dependency preparation's temporary expansion.

## Baseline sizing

For a research-group instance start with:

- 2 vCPU;
- 2–4 GiB RAM;
- 1–4 GiB of `/tmp` space;
- `LATEXMK_MAX_CONCURRENT_COMPILES=1` (or `2` only after testing);
- an edge/PaaS request timeout at least 30 seconds above `LATEXMK_COMPILE_TIMEOUT`.

TikZ, complex fonts, Glossaries, Biber, and large images substantially increase CPU, memory, and temporary-disk requirements.

## Important environment variables

| Variable | Default |
| --- | --- |
| `PORT` | `8080` |
| `LATEXMK_AUTH_MODE` | `token` |
| `LATEXMK_API_TOKEN_FILE` | empty; mutually exclusive with `LATEXMK_API_TOKEN`; regular-file symlinks are accepted |
| `LATEXMK_IMAGE_PROFILE` | `development` |
| `LATEXMK_ENGINES` | `xelatex,lualatex,pdflatex` |
| `LATEXMK_COMPILE_TIMEOUT` | `2m` |
| `LATEXMK_MAX_UPLOAD_BYTES` | `64MiB` per v2 blob |
| `LATEXMK_MAX_EXPANDED_BYTES` | `256MiB` per project |
| `LATEXMK_MAX_ARTIFACT_BYTES` | `128MiB` |
| `LATEXMK_MAX_FILES` | `10000` |
| `LATEXMK_MAX_CONCURRENT_COMPILES` | `CPU/2`, minimum 1 |
| `LATEXMK_MAX_QUEUED_JOBS` | `100` |
| `LATEXMK_MAX_UPLOAD_SESSIONS` | `64` |
| `LATEXMK_MAX_LOG_BYTES` | `8MiB` per stream |
| `LATEXMK_MAX_STATE_BYTES` | `2GiB` |
| `LATEXMK_RESOURCE_MODE` | `prepare` (also `existing` or `disabled`) |
| `LATEXMK_RESOURCE_ARCHIVE_UPLOADS` | `true` |
| `LATEXMK_RESOURCE_ARCHIVE_DOWNLOADS` | `true` |
| `LATEXMK_REQUIRE_PINNED_INDEX` | `false` |
| `LATEXMK_SHUTDOWN_TIMEOUT` | `15s` total |
| `LATEXMK_RESOURCE_CACHE_DIR` | `STATE_DIR/environments`; separately accounted |
| `LATEXMK_RESOURCE_CACHE_BYTES` | `4GiB`, including package archives and prepared trees |
| `LATEXMK_MAX_RESOURCE_BYTES` | `512MiB` expanded per environment |
| `LATEXMK_MAX_RESOURCE_FILES` | `20000` per environment |
| `LATEXMK_RESOURCE_OWNER_BYTES` | `1GiB` of resource manifests per owner |
| `LATEXMK_MAX_RESOURCE_ENVIRONMENTS` | `64` per owner |
| `LATEXMK_MAX_CONCURRENT_RESOURCE_PREPARES` | `2` |
| `LATEXMK_RESOURCE_PREPARE_TIMEOUT` | `5m` |
| `LATEXMK_RESOURCE_RETENTION` | `168h` |
| `LATEXMK_RESOURCE_REGISTRY_FILE` | empty; administrator's baseline/resource JSON |
| `LATEXMK_RUNTIME_INVENTORY_DIR` | `/usr/local/lib/latexmk` |
| `LATEXMK_RESULT_RETENTION` | `168h` |
| `LATEXMK_SNAPSHOT_RETENTION` | `168h` |
| `LATEXMK_BLOB_RETENTION` | `168h` |
| `LATEXMK_STATE_SWEEP_INTERVAL` | `1h` |
| `LATEXMK_ALLOW_SHELL_ESCAPE` | `false` |
| `LATEXMK_ENABLE_LEGACY_COMPILE` | `false` |
| `LATEXMK_TEMP_DIR` | system temporary directory |
| `LATEXMK_STATE_DIR` | `/tmp/latexmk-state` |
| `LATEXMK_DATABASE_MODE` | `postgres` (`pglite` is supported) |
| `LATEXMK_CORS_ORIGINS` | empty (same-origin); comma-separated exact Dashboard origins |

Invalid booleans, durations, byte sizes, resource limits, or CORS origins fail server startup instead of silently falling back. A CORS origin must be an exact `http://` or `https://` origin; `*` and path-bearing URLs are rejected.

The resource directory cannot contain project state or overlap its managed source/result/checkpoint subtrees. Resource collection removes expired, unpinned environments and unreferenced blobs/archives; queued/running jobs and live sessions retain leases. A removed cache entry can be prepared again from its lock. Catalog resources retain their owner and export policy even when file contents are deduplicated. Do not use a public font catalog entry for a private installation merely to obtain cache reuse.

The administrator registry has `default`, `baselines` and `resources` fields. Baselines use the public inventory schema from [API](API.md#resource-environments), with a digest-pinned runner `image`, TeX Live snapshot, installed package revisions, engines, toolchain and `fontLookup` (`files` or `names`). Registering alternate baselines requires an already isolated controller with `LATEXMK_RUNNER_IMAGE` and a unique namespace; native compilation deployments cannot add Docker execution through the registry. All distinct images are checked at startup and must include the matching application worker binary. Resource entries have `ref`, a server-only `directory`, `kind`, `redistribution`, `licenseFiles`, optional exact `files`, and `owners` (empty means the catalog entry is public). Projects reference the immutable `ref`; they never choose a host directory or runner image. Register a genuine target-specific image and inventory before claiming target-environment verification; changing an inventory label does not reproduce a publishing service.

Use the [deployment plan](DEPLOYMENT.md#plan-an-image-only-deployment) to check effective settings, provenance and provider-side work before restarting. Positive resource limits bound permitted work. Use `LATEXMK_RESOURCE_MODE` to restrict provisioning. Setting `LATEXMK_MAX_REALTIME_SESSIONS=0` disables sessions and `LATEXMK_MAX_COMPILE_CACHE_BYTES=0` disables reuse. Resource limits and `LATEXMK_COMPILE_CACHE_RETENTION` still require positive values. Disabled reuse suspends automatic pruning of portable entries. Re-enabling reuse restores normal expiry checks. `LATEXMK_RESULT_RETENTION` also bounds terminal job metadata.

## Shutdown and drain

SIGINT and SIGTERM close admission. Readiness returns HTTP 503 with `server_draining` so the load balancer can stop routing new jobs. Health checks, job and session reads, event streams, downloads, cancellation and cleanup remain available during drain. Clients may renew an existing valid lease only up to the cutoff. New uploads, jobs, resource preparation, sessions and revisions are rejected. Previously accepted jobs and the latest pending revision for each session remain scheduled.

The drain window uses `LATEXMK_SHUTDOWN_TIMEOUT` minus the smaller of two seconds and one fifth of that budget. The default gives 13 seconds of drain and two seconds for cancellation and shutdown. At the cutoff the controller cancels unfinished jobs, records terminal status and closes streams and workers within the remaining budget. A database outage can prevent durable cancellation. Failure to shut down within the budget is logged and exits unsuccessfully. Allow additional platform grace time for process termination.

Drain leaves ready environments and persistent cache entries in place. Realtime checkpoints expire with their session. Deploy a changed policy by restarting the controller. No runtime policy mutation endpoint is required.

## Image pinning

Build the TeX runtime separately using `latexmk-deploy runtime-bundle`. The runtime lock pins upstream images and a matching date-specific TeX repository. Publish the runtime, then pin the application to its digest:

```sh
node packages/deploy/dist/index.js bundle \
  --profile slim \
  --runtime-image 'registry.example.edu/latexmk-runtime@sha256:REPLACE_WITH_DIGEST' \
  --out dist/app
```

Replace the placeholder with the published digest. The application Dockerfile only compiles/copies the server binary. A cold PaaS builder pulls the runtime; it does not install thousands of TeX packages. See the [deployment guide](../packages/deploy/README.md) for runtime publishing, automatic CI selection, cache import/export, and measurement.

CI selects runtimes automatically from the hash of each profile's actual build inputs. Missing recipes are built and verified before the application uses their immutable digests; server-only updates reuse the verified recipe. Repository runtime variables and the old variable-update script are no longer needed. See [automatic image CI](../packages/deploy/README.md#automatic-image-ci) for branch testing without publication, deliberate OS refreshes, and failure behavior.

Use `latexmk meta` to verify the remote toolchain actually running the image.

## Continuous clients

Run the host CLI against the deployed API:

```sh
latexmk --realtime --server-cache reuse --target paper
# Ordinary independent jobs, including servers without realtime support:
latexmk watch --target paper
```

Configure both modes through `watch.{interval,debounce,maxWait}` in the user or project JSON, or through `LATEXMK_WATCH_*` and CLI flags. See [watch configuration](CONFIGURATION.md#watching-changes). Realtime workspace reuse requires the isolated runner; fresh realtime sessions can use the native compiler. [Realtime deployment](REALTIME.md#runner-configuration) documents runner/session limits, explicit lease renewal and restart behavior.

## PostgreSQL and PGlite

The server uses GORM/pgx over the PostgreSQL protocol and creates its tables and indexes on startup. Full PostgreSQL should only be reachable by the server, via TLS or a PaaS private network. PGlite socket does not provide TLS and should be restricted to single-instance development or demonstrations; its URL must use `sslmode=disable`.

`LATEXMK_STATE_DIR` holds content-addressed source blobs and job result archives. Do not expose it as a static-file directory. Keep its volume permission-restricted, bounded, and covered by an explicit retention policy.

When Dashboard and API have different origins, add the Dashboard's exact origin (for example `https://latex-console.example.edu`) to `LATEXMK_CORS_ORIGINS`. Do not use `*` for a console that holds administrative tokens.

Store bootstrap tokens in the PaaS secret manager, never in the image or the repository. The bootstrap token is an emergency administrator credential; rotate or remove it after a separate recovery route exists.

## Monitoring

Collect at least:

- HTTP 5xx count;
- compilation `success=false` rate;
- `duration_ms` distribution and timeouts;
- upload and queue rejection reasons;
- temporary-disk, state-volume, and memory use;
- active compiles, queued jobs, realtime sessions and PaaS queue time;
- cache sweep errors and reclaimed bytes.

Logs are JSON and include `request_id`; they do not log project content, tokens, or database URLs.

`compile job stages` logs include queue, materialization, execution, result archive, persistence, cache publication and total worker timings, correlated by job/session/revision. `compile_runner_ms` is nested in execution and covers the final compiler attempt plus artifact collection; `execute_overhead_ms` is the remainder and may include an earlier failed warm attempt. `workspace_reuse` and `cold_retry` distinguish those paths. Do not sum nested measurements into the total again.

Client-side stage timing is off unless that CLI process sets `LATEXMK_REALTIME_DIAGNOSTICS=1`. It writes `realtime_diagnostics` JSON lines to stderr. Use [controlled realtime measurements](REALTIME.md#stage-timing-and-controlled-measurements) to correlate client/server phases; enabling this variable on the server does not instrument a remote CLI.
