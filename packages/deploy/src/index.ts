#!/usr/bin/env node

import { chmod, cp, mkdir, readFile, readdir, realpath, rm, stat, writeFile } from 'node:fs/promises';
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';

const packageRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const repoRoot = path.resolve(packageRoot, '..', '..');
const DEFAULT_TEXLIVE_ARCHIVE_MIRRORS = [
  'https://ctan.uib.no/systems/texlive/tlnet',
  'https://mirrors.tuna.tsinghua.edu.cn/CTAN/systems/texlive/tlnet',
  'https://mirrors.ustc.edu.cn/CTAN/systems/texlive/tlnet',
];

const DEPLOYMENT_PRESETS = {
  'railway-serverless': {
    compileTimeout: '3m',
    maxConcurrent: '1',
    maxQueued: '2',
    maxUploadBytes: '32MiB',
    maxExpandedBytes: '128MiB',
    maxArtifactBytes: '32MiB',
    maxFiles: '2000',
    maxLogBytes: '2MiB',
    maxStateBytes: '256MiB',
    resourceCacheBytes: '64MiB',
    maxResourceBytes: '8MiB',
    resourceOwnerBytes: '64MiB',
    maxResourceFiles: '4000',
    maxResourcePrepares: '1',
    maxUploadSessions: '16',
    resultRetention: '24h',
    snapshotRetention: '48h',
    blobRetention: '48h',
    stateSweepInterval: '15m',
    tmpfsSize: '384m',
    memoryLimit: '1g',
    pidsLimit: '128',
    stateDir: '/tmp/latexmk-state',
    stateVolume: false,
  },
  'lightsail-tokyo': {
    compileTimeout: '5m',
    maxConcurrent: '1',
    maxQueued: '12',
    maxUploadBytes: '64MiB',
    maxExpandedBytes: '256MiB',
    maxArtifactBytes: '96MiB',
    maxFiles: '5000',
    maxLogBytes: '4MiB',
    maxStateBytes: '3GiB',
    resourceCacheBytes: '512MiB',
    maxResourceBytes: '64MiB',
    resourceOwnerBytes: '256MiB',
    maxResourceFiles: '10000',
    maxResourcePrepares: '1',
    maxUploadSessions: '64',
    resultRetention: '168h',
    snapshotRetention: '168h',
    blobRetention: '168h',
    stateSweepInterval: '1h',
    tmpfsSize: '768m',
    memoryLimit: '2g',
    pidsLimit: '192',
    stateDir: '/var/lib/latexmk',
    stateVolume: true,
  },
  railway: {
    compileTimeout: '4m',
    maxConcurrent: '1',
    maxQueued: '5',
    maxUploadBytes: '48MiB',
    maxExpandedBytes: '192MiB',
    maxArtifactBytes: '64MiB',
    maxFiles: '5000',
    maxLogBytes: '4MiB',
    maxStateBytes: '512MiB',
    resourceCacheBytes: '128MiB',
    maxResourceBytes: '16MiB',
    resourceOwnerBytes: '128MiB',
    maxResourceFiles: '8000',
    maxResourcePrepares: '1',
    maxUploadSessions: '32',
    resultRetention: '72h',
    snapshotRetention: '72h',
    blobRetention: '72h',
    stateSweepInterval: '30m',
    tmpfsSize: '640m',
    memoryLimit: '1g',
    pidsLimit: '160',
    stateDir: '/var/lib/latexmk',
    stateVolume: true,
  },
};

async function main(argv: string[]) {
  const [command = 'help', ...rest] = argv;
  if (command === 'help' || command === '--help' || command === '-h') {
    printHelp();
    return 0;
  }
  if (command === 'version' || command === '--version') {
    console.log('latexmk-deploy 0.6.0');
    return 0;
  }
  if (command !== 'plan' && command !== 'bundle' && command !== 'runtime-bundle') {
    throw new Error(`unknown command: ${command}`);
  }
  const options = parseBundleOptions(rest, command);
  if (command === 'runtime-bundle') await runtimeBundle(options);
  else {
    const lock = await readRuntimeLock();
    const sources = await captureTeXLiveSources(options, lock);
    const plan = deploymentPlan(options, sources.policy);
    if (command === 'plan') console.log(JSON.stringify(plan, null, 2));
    else await bundle(options, lock, sources, plan);
  }
  return 0;
}

const APP_POLICY_FLAGS = {
  'shutdown-timeout': { type: 'string' },
  'max-realtime-sessions': { type: 'string' },
  'max-compile-cache-bytes': { type: 'string' },
  'compile-cache-retention': { type: 'string' },
  'resource-mode': { type: 'string' },
  'resource-archive-uploads': { type: 'string' },
  'resource-archive-downloads': { type: 'string' },
  'require-pinned-index': { type: 'string' },
} as const;

function parseBundleOptions(args: string[], command: 'plan' | 'bundle' | 'runtime-bundle') {
  const { values } = parseArgs({
    args,
    options: {
      profile: { type: 'string' },
      auth: { type: 'string' },
      database: { type: 'string' },
      preset: { type: 'string' },
      out: { type: 'string' },
      tag: { type: 'string' },
      'runtime-image': { type: 'string' },
      'texlive-image': { type: 'string' },
      'texlive-repository': { type: 'string' },
      'texlive-archive-mirror': { type: 'string', multiple: true },
      'texlive-package-index': { type: 'string' },
      'texlive-package-index-sha256': { type: 'string' },
      platform: { type: 'string' },
      'cache-from': { type: 'string', multiple: true },
      'cache-to': { type: 'string', multiple: true },
      save: { type: 'string' },
      engines: { type: 'string' },
      'compile-timeout': { type: 'string' },
      'max-concurrent': { type: 'string' },
      ...APP_POLICY_FLAGS,
      'resource-cache-bytes': { type: 'string' },
      'max-resource-bytes': { type: 'string' },
      'resource-owner-bytes': { type: 'string' },
      'max-resource-files': { type: 'string' },
      'max-resource-prepares': { type: 'string' },
      'server-source': { type: 'string' },
      'shared-source': { type: 'string' },
      push: { type: 'boolean' },
      build: { type: 'boolean' },
      force: { type: 'boolean' },
      'allow-shell-escape': { type: 'boolean' },
      'external-database': { type: 'boolean' },
    },
    strict: true,
    allowPositionals: false,
  });
  for (const [name, value] of Object.entries(values)) {
    const items = Array.isArray(value) ? value : [value];
    if (items.some((item) => typeof item === 'string' && item === '')) throw new Error(`--${name} requires a value`);
  }
  const selectedPreset = resolvePreset(values.preset);
  const preset = selectedPreset ? DEPLOYMENT_PRESETS[selectedPreset] : undefined;
  const flags = new Set(Object.keys(values));
  if (command === 'plan') {
    for (const name of ['out', 'build', 'force', 'push', 'save', 'cache-from', 'cache-to']) {
      if (flags.has(name)) throw new Error(`--${name} cannot be used with the read-only plan command`);
    }
  }
  if (command === 'runtime-bundle') {
    for (const name of Object.keys(APP_POLICY_FLAGS)) {
      if (flags.has(name)) throw new Error(`--${name} configures the application server`);
    }
  }
  const options = {
    command,
    flags,
    profile: values.profile ?? 'slim',
    runtimeImage: values['runtime-image'] ?? '',
    texliveImage: values['texlive-image'] ?? '',
    texliveRepository: values['texlive-repository'] ?? '',
    texliveArchiveMirrors: orderedHTTPSURLs(values['texlive-archive-mirror'] ?? DEFAULT_TEXLIVE_ARCHIVE_MIRRORS),
    texlivePackageIndex: values['texlive-package-index'] ? path.resolve(values['texlive-package-index']) : '',
    texlivePackageIndexSHA256: values['texlive-package-index-sha256'] ?? '',
    platform: values.platform ?? '',
    cacheFrom: values['cache-from'] ?? [],
    cacheTo: values['cache-to'] ?? [],
    push: values.push ?? false,
    auth: values.auth ?? 'token',
    database: values.database ?? 'postgres',
    out: path.resolve(values.out ?? path.join('dist', command === 'bundle' ? 'latexmk-paas' : 'latexmk-runtime')),
    tag: values.tag ?? '',
    build: values.build ?? false,
    save: values.save ? path.resolve(values.save) : '',
    force: values.force ?? false,
    allowShellEscape: values['allow-shell-escape'] ?? false,
    engines: values.engines ?? '',
    preset: selectedPreset,
    externalDatabase: values['external-database'] ?? false,
    shutdownTimeout: values['shutdown-timeout'] ?? '15s',
    maxRealtimeSessions: values['max-realtime-sessions'] ?? '16',
    maxCompileCacheBytes: values['max-compile-cache-bytes'] ?? '16MiB',
    compileCacheRetention: values['compile-cache-retention'] ?? '24h',
    resourceMode: values['resource-mode'] ?? 'prepare',
    resourceArchiveUploads: values['resource-archive-uploads'] ?? 'true',
    resourceArchiveDownloads: values['resource-archive-downloads'] ?? 'true',
    requirePinnedIndex: values['require-pinned-index'] ?? 'false',
    maxQueued: '100',
    maxUploadBytes: '64MiB',
    maxExpandedBytes: '256MiB',
    maxArtifactBytes: '128MiB',
    maxFiles: '10000',
    maxLogBytes: '8MiB',
    maxStateBytes: '2GiB',
    maxUploadSessions: '64',
    resultRetention: '168h',
    snapshotRetention: '168h',
    blobRetention: '168h',
    stateSweepInterval: '1h',
    tmpfsSize: '1g',
    memoryLimit: '2g',
    pidsLimit: '256',
    stateDir: '/var/lib/latexmk',
    stateVolume: true,
    ...preset,
    resourceCacheBytes: values['resource-cache-bytes'] ?? preset?.resourceCacheBytes ?? '512MiB',
    maxResourceBytes: values['max-resource-bytes'] ?? preset?.maxResourceBytes ?? '64MiB',
    resourceOwnerBytes: values['resource-owner-bytes'] ?? preset?.resourceOwnerBytes ?? '256MiB',
    maxResourceFiles: values['max-resource-files'] ?? preset?.maxResourceFiles ?? '10000',
    maxResourcePrepares: values['max-resource-prepares'] ?? preset?.maxResourcePrepares ?? '2',
    compileTimeout: values['compile-timeout'] ?? preset?.compileTimeout ?? '2m',
    maxConcurrent: values['max-concurrent'] ?? preset?.maxConcurrent ?? '2',
    serverSource: path.resolve(values['server-source'] ?? path.join(repoRoot, 'packages', 'server')),
    sharedSource: path.resolve(values['shared-source'] ?? path.join(repoRoot, 'packages', 'shared')),
  };
  if (!['prepare', 'existing', 'disabled'].includes(options.resourceMode))
    throw new Error('--resource-mode must be prepare, existing, or disabled');
  for (const name of ['resource-archive-uploads', 'resource-archive-downloads', 'require-pinned-index'] as const) {
    if (values[name] !== undefined && !['true', 'false'].includes(values[name]))
      throw new Error(`--${name} must be true or false`);
  }
  for (const [name, value] of [
    ['max-resource-files', options.maxResourceFiles],
    ['max-resource-prepares', options.maxResourcePrepares],
    ['max-concurrent', options.maxConcurrent],
    ['max-realtime-sessions', options.maxRealtimeSessions],
  ]) {
    if (name === 'max-realtime-sessions' && value === '0') continue;
    if (!/^[1-9][0-9]*$/.test(value) || !Number.isSafeInteger(Number(value)))
      throw new Error(`--${name} must be a positive integer`);
  }
  if (Number(options.maxResourceFiles) > 1_000_000) throw new Error('--max-resource-files exceeds 1000000');
  const cache = byteLimit('resource-cache-bytes', options.resourceCacheBytes);
  const owner = byteLimit('resource-owner-bytes', options.resourceOwnerBytes);
  const environment = byteLimit('max-resource-bytes', options.maxResourceBytes);
  if (environment > cache || environment > owner)
    throw new Error('resource cache and owner limits must cover one environment');
  if (options.maxCompileCacheBytes !== '0') byteLimit('max-compile-cache-bytes', options.maxCompileCacheBytes);
  durationSeconds('compile-timeout', options.compileTimeout);
  durationSeconds('compile-cache-retention', options.compileCacheRetention);
  const stopGracePeriod = `${durationSeconds('shutdown-timeout', options.shutdownTimeout) + 5}s`;
  if (!['slim', 'full'].includes(options.profile)) throw new Error('--profile must be slim or full');
  if (!['none', 'token', 'postgres'].includes(options.auth)) throw new Error('--auth must be none, token, or postgres');
  if (!['postgres', 'pglite'].includes(options.database)) throw new Error('--database must be postgres or pglite');
  if (options.database === 'pglite' && options.auth !== 'postgres')
    throw new Error('--database pglite requires --auth postgres');
  if (options.externalDatabase && (options.auth !== 'postgres' || options.database !== 'postgres'))
    throw new Error('--external-database requires --auth postgres --database postgres');
  if (options.preset && options.auth === 'none') throw new Error('--auth none cannot be used with a deployment preset');
  if (/[\r\n\0]/.test(options.engines)) throw new Error('--engines must be a single configuration value');
  if (!options.engines) options.engines = profileDefaults(options.profile).LATEXMK_ENGINES;
  options.engines = [
    ...new Set(
      options.engines
        .split(',')
        .map((name) => name.trim())
        .filter(Boolean),
    ),
  ].join(',');
  if (!options.engines) throw new Error('--engines must include at least one engine');
  if (command === 'runtime-bundle' && options.runtimeImage) throw new Error('--runtime-image belongs to bundle');
  if (!options.runtimeImage) options.runtimeImage = `latexmk-runtime:${options.profile}-local`;
  if (!options.tag)
    options.tag = command === 'runtime-bundle' ? `latexmk-runtime:${options.profile}-local` : 'latexmk-server:local';
  for (const [name, value] of [
    ['--runtime-image', options.runtimeImage],
    ['--tag', options.tag],
  ]) {
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._/:-]*(?:@sha256:[a-f0-9]{64})?$/.test(value))
      throw new Error(`invalid ${name} reference`);
  }
  if (
    options.platform &&
    !options.platform.split(',').every((value) => /^[a-z0-9]+\/[a-z0-9]+(?:\/[a-z0-9]+)?$/.test(value))
  )
    throw new Error('--platform must contain Docker platform names such as linux/amd64');
  if (options.texliveImage && !/^[a-zA-Z0-9][a-zA-Z0-9._/:-]*@sha256:[a-f0-9]{64}$/.test(options.texliveImage))
    throw new Error('--texlive-image must be pinned by sha256 digest');
  if (options.texliveRepository && !/^https:\/\/[^\s"'`$\\]+$/.test(options.texliveRepository))
    throw new Error('--texlive-repository must be an HTTPS URL');
  if (options.texliveRepository) orderedHTTPSURLs([options.texliveRepository]);
  if (Boolean(options.texlivePackageIndex) !== Boolean(options.texlivePackageIndexSHA256))
    throw new Error('--texlive-package-index and --texlive-package-index-sha256 must be used together');
  if (options.texlivePackageIndexSHA256 && !/^[a-f0-9]{64}$/.test(options.texlivePackageIndexSHA256))
    throw new Error('--texlive-package-index-sha256 must contain 64 lowercase hexadecimal characters');
  if (command !== 'runtime-bundle' && (options.texliveImage || options.texliveRepository))
    throw new Error('TeX options belong to runtime-bundle');
  if (options.push && !options.build) throw new Error('--push requires --build');
  if (options.push && options.save) throw new Error('--save cannot be combined with --push');
  if (options.platform.includes(',') && options.build && !options.push)
    throw new Error('multi-platform builds require --push');
  if (options.save && !options.build) throw new Error('--save requires --build');
  return { ...options, stopGracePeriod };
}

function resolvePreset(value = ''): keyof typeof DEPLOYMENT_PRESETS | '' {
  if (value && !Object.hasOwn(DEPLOYMENT_PRESETS, value))
    throw new Error('--preset must be railway-serverless, lightsail-tokyo, or railway');
  return value as keyof typeof DEPLOYMENT_PRESETS | '';
}

function profileDefaults(profile: string) {
  return {
    LATEXMK_IMAGE_PROFILE: profile === 'slim' ? 'xelatex-cjk-slim' : 'texlive-full',
    LATEXMK_ENGINES: profile === 'slim' ? 'xelatex' : 'xelatex,lualatex,pdflatex',
  };
}

// Reject impossible server budgets before replacing the bundle directory.
function byteLimit(name: string, value: string) {
  const units: Record<string, bigint> = {
    '': 1n,
    kb: 1000n,
    mb: 1000n ** 2n,
    gb: 1000n ** 3n,
    kib: 1024n,
    mib: 1024n ** 2n,
    gib: 1024n ** 3n,
  };
  const match = /^(\d+)(?:\.(\d+))?([kmg]i?b)?$/i.exec(value);
  if (!match || value.length > 128 || (match[2] && !match[3]))
    throw new Error(`--${name} must be a positive byte quantity`);
  const [, whole, fraction = '', suffix = ''] = match;
  const bytes = (BigInt(whole + fraction) * units[suffix.toLowerCase()]) / 10n ** BigInt(fraction.length);
  let max = (1n << 63n) - 1n;
  if (name === 'max-resource-bytes') max = (max - 1n) / 8n;
  if (name === 'resource-cache-bytes') max /= 2n;
  if (name === 'max-compile-cache-bytes') max = (max - (16n << 20n) - 1n) / 2n;
  if (bytes < 1n || bytes > max) throw new Error(`--${name} is outside the supported byte range`);
  return bytes;
}

// Compose otherwise sends SIGKILL after 10s, before the default 15s drain.
function durationSeconds(name: string, value: string) {
  const units: Record<string, number> = { h: 3600e9, m: 60e9, s: 1e9, ms: 1e6, us: 1e3, µs: 1e3, μs: 1e3, ns: 1 };
  const term = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/y;
  let nanos = 0;
  const error = new Error(`--${name} must be a positive Go duration`);
  while (term.lastIndex < value.length) {
    const part = term.exec(value);
    if (!part) throw error;
    nanos += Math.floor(Number(part[1]) * units[part[2]]);
  }
  if (nanos < 1 || nanos >= 2 ** 63) throw error;
  return Math.ceil(nanos / 1e9);
}

type BundleOptions = ReturnType<typeof parseBundleOptions>;

function orderedHTTPSURLs(values: string[]): string[] {
  const urls: string[] = [];
  for (const value of values) {
    let url: URL;
    try {
      url = new URL(value);
    } catch {
      throw new Error('TeX Live sources must be absolute HTTPS URLs');
    }
    if (
      url.protocol !== 'https:' ||
      !url.hostname ||
      url.username ||
      url.password ||
      url.search ||
      url.hash ||
      value.length > 4096 ||
      /[\s"'`$\\]/.test(value)
    )
      throw new Error('TeX Live sources must be HTTPS URLs without credentials, queries or fragments');
    const normalized = url.href.replace(/\/+$/, '');
    if (!urls.includes(normalized)) urls.push(normalized);
  }
  if (urls.length > 8) throw new Error('At most eight TeX Live archive mirrors are supported');
  return urls;
}

interface PackageIndexDescriptor {
  version: 1;
  path: string;
  sha256: string;
  repository: string;
  texliveYear: number;
}

interface TeXLiveSources {
  version: 1;
  archiveMirrors: string[];
  packageIndex?: PackageIndexDescriptor;
}

async function captureTeXLiveSources(options: BundleOptions, lock: RuntimeLock) {
  const policy: TeXLiveSources = { version: 1, archiveMirrors: options.texliveArchiveMirrors };
  let index: Buffer | undefined;
  if (options.texlivePackageIndex) {
    const info = await stat(options.texlivePackageIndex);
    if (!info.isFile() || info.size === 0 || info.size > 100 * 1024 * 1024)
      throw new Error('--texlive-package-index must be a non-empty regular file of at most 100 MiB');
    index = await readFile(options.texlivePackageIndex);
    if (index.length === 0 || index.length > 100 * 1024 * 1024)
      throw new Error('--texlive-package-index changed size or exceeds 100 MiB');
    const sha256 = createHash('sha256').update(index).digest('hex');
    if (sha256 !== options.texlivePackageIndexSHA256)
      throw new Error('--texlive-package-index does not match --texlive-package-index-sha256');
    const repository = options.texliveRepository || lock.repository;
    validatePackageIndex(index, repository, lock.texliveYear);
    policy.packageIndex = {
      version: 1,
      path: 'texlive-package-index.tlpdb',
      sha256,
      repository,
      texliveYear: lock.texliveYear,
    };
  }
  return { policy, index };
}

function validatePackageIndex(data: Buffer, repository: string, year: number) {
  const text = data.toString('utf8');
  if (text.includes('\0') || !Buffer.from(text, 'utf8').equals(data))
    throw new Error('TeX Live package index must be plain UTF-8 tlmgr dump-tlpdb output');
  const locations = [...text.matchAll(/^location-url(?:[\t ]+([^\r\n]*))?\r?$/gm)];
  if (locations.some((match) => match[1]?.trim().replace(/\/+$/, '') !== repository.replace(/\/+$/, '')))
    throw new Error('TeX Live package index location-url must match the pinned snapshot repository');
  if (!new RegExp(`^depend release/${year}\\r?$`, 'm').test(text))
    throw new Error(`TeX Live package index must declare release/${year}`);
  if (!/^name 00texlive\.config\r?$/m.test(text) || !/^containerchecksum [a-f0-9]{128}\r?$/m.test(text))
    throw new Error('TeX Live package index must contain the remote release metadata and archive checksums');
}

async function writeTeXLiveSources(out: string, captured: Awaited<ReturnType<typeof captureTeXLiveSources>>) {
  const directory = path.join(out, 'texlive-resources');
  await mkdir(directory);
  await writeFile(path.join(directory, 'texlive-sources.json'), JSON.stringify(captured.policy, null, 2) + '\n');
  if (captured.index && captured.policy.packageIndex) {
    await writeFile(path.join(directory, 'texlive-package-index.tlpdb'), captured.index);
    await writeFile(
      path.join(directory, 'texlive-package-index.json'),
      JSON.stringify(captured.policy.packageIndex, null, 2) + '\n',
    );
    await writeFile(
      path.join(directory, 'texlive-package-index.sha256'),
      `${captured.policy.packageIndex.sha256}  texlive-package-index.tlpdb\n`,
    );
  }
  await chmod(directory, 0o755);
  for (const name of await readdir(directory)) await chmod(path.join(directory, name), 0o644);
}

async function bundle(
  options: BundleOptions,
  lock: RuntimeLock,
  sources: Awaited<ReturnType<typeof captureTeXLiveSources>>,
  plan: DeploymentPlan,
) {
  await assertSeparateOutput(options.out, options.serverSource);
  await assertSeparateOutput(options.out, options.sharedSource);
  await ensureSource(options.serverSource);
  await ensureSource(options.sharedSource);
  await prepareOutput(options.out, options.force);
  await writeTeXLiveSources(options.out, sources);
  await cp(options.serverSource, path.join(options.out, 'server'), {
    recursive: true,
    filter(source) {
      const base = path.basename(source);
      return !['dist', '.git', '.DS_Store', 'node_modules', 'coverage'].includes(base);
    },
  });
  await cp(options.sharedSource, path.join(options.out, 'shared'), {
    recursive: true,
    filter(source) {
      return !['dist', '.git', '.DS_Store', 'node_modules', 'coverage'].includes(path.basename(source));
    },
  });
  const template = await readFile(path.join(packageRoot, 'templates', 'Dockerfile.app'), 'utf8');
  await writeFile(
    path.join(options.out, 'Dockerfile'),
    template
      .replaceAll(
        '__GO_CACHE_MOUNT__',
        options.preset.startsWith('railway') ? '' : '--mount=type=cache,target=/root/.cache/go-build,sharing=locked',
      )
      .replaceAll('__DOCKER_CLI_IMAGE__', lock.dockerCliImage)
      .replaceAll('__GO_IMAGE__', lock.goImage)
      .replaceAll('__RUNTIME_IMAGE__', options.runtimeImage)
      .replaceAll('__IMAGE_PROFILE__', plan.image.environment.LATEXMK_IMAGE_PROFILE),
  );
  await writeFile(
    path.join(options.out, '.dockerignore'),
    [
      '**',
      '!server/',
      '!server/**',
      '!shared/',
      '!shared/**',
      '!texlive-resources/',
      '!texlive-resources/**',
      'server/dist/',
      'server/.git/',
      'server/node_modules/',
      'server/coverage/',
      '**/*_test.go',
      '**/testdata/',
      '**/*.md',
      '**/.DS_Store',
      '**/*.tar',
      '**/*.zip',
    ].join('\n') + '\n',
  );
  await writeFile(path.join(options.out, 'deployment-plan.json'), JSON.stringify(plan, null, 2) + '\n');
  await writeFile(path.join(options.out, '.env.example'), renderEnv(options, plan), 'utf8');
  await writeFile(path.join(options.out, 'compose.yaml'), renderCompose(options, plan), 'utf8');
  if (options.preset.startsWith('railway')) {
    await writeFile(
      path.join(options.out, 'railway.json'),
      JSON.stringify(
        {
          build: { builder: 'DOCKERFILE', dockerfilePath: 'Dockerfile' },
          deploy: {
            healthcheckPath: '/healthz',
            healthcheckTimeout: 300,
            restartPolicyType: 'ON_FAILURE',
            restartPolicyMaxRetries: 10,
          },
        },
        null,
        2,
      ) + '\n',
    );
  }
  await writeFile(path.join(options.out, 'README.md'), renderReadme(options, plan), 'utf8');
  await writeFile(
    path.join(options.out, 'latexmk-deploy.json'),
    `${JSON.stringify(
      {
        schemaVersion: 2,
        runtimeImage: options.runtimeImage,
        generatedAt: new Date().toISOString(),
        profile: options.profile,
        authMode: options.auth,
        databaseMode: options.database,
        deploymentPreset: options.preset || 'custom',
        externalDatabase: options.externalDatabase,
        imageTag: options.tag,
        engines: options.engines.split(','),
        deploymentPlan: 'deployment-plan.json',
        shellEscapeAllowed: options.allowShellEscape,
        texliveSources: sources.policy,
      },
      null,
      2,
    )}\n`,
    'utf8',
  );
  console.log(`deployment bundle: ${options.out}`);
  await buildImage(options);
}

interface RuntimeLock {
  schemaVersion: number;
  texliveYear: number;
  repository: string;
  goImage: string;
  dockerCliImage: string;
  images: Record<string, string>;
}

async function readRuntimeLock(): Promise<RuntimeLock> {
  return JSON.parse(await readFile(path.join(packageRoot, 'runtime', 'lock.json'), 'utf8')) as RuntimeLock;
}

async function runtimeBundle(options: BundleOptions) {
  const lock = await readRuntimeLock();
  const sources = await captureTeXLiveSources(options, lock);
  await prepareOutput(options.out, options.force);
  await writeTeXLiveSources(options.out, sources);
  const image = options.texliveImage || lock.images[options.profile];
  const repository = options.texliveRepository || lock.repository;
  const defaults = profileDefaults(options.profile);
  const template = await readFile(path.join(packageRoot, 'runtime', 'Dockerfile'), 'utf8');
  await writeFile(
    path.join(options.out, 'Dockerfile'),
    template
      .replaceAll('__TEXLIVE_IMAGE__', image)
      .replaceAll('__TEXLIVE_REPOSITORY__', repository)
      .replaceAll('__TEXLIVE_YEAR__', String(lock.texliveYear))
      .replaceAll('__PROFILE__', options.profile)
      .replaceAll('__IMAGE_PROFILE__', defaults.LATEXMK_IMAGE_PROFILE)
      .replaceAll('__ENGINES__', defaults.LATEXMK_ENGINES),
  );
  for (const name of [
    'install-texlive.sh',
    'capture-package-index.sh',
    'smoke.sh',
    'font-smoke.tex',
    'font-inventory.sh',
  ]) {
    await cp(path.join(packageRoot, 'runtime', name), path.join(options.out, name));
  }
  await cp(
    path.join(packageRoot, 'runtime', `packages.${options.profile}.txt`),
    path.join(options.out, 'packages.txt'),
  );
  await cp(
    path.join(packageRoot, 'templates', 'rename-compat-fonts.py'),
    path.join(options.out, 'rename-compat-fonts.py'),
  );
  await writeFile(
    path.join(options.out, '.dockerignore'),
    '**\n!packages.txt\n!install-texlive.sh\n!capture-package-index.sh\n!smoke.sh\n!font-smoke.tex\n!font-inventory.sh\n!rename-compat-fonts.py\n!texlive-resources/\n!texlive-resources/**\n',
  );
  await writeFile(
    path.join(options.out, 'runtime-lock.json'),
    JSON.stringify({ ...lock, profile: options.profile, image, repository, texliveSources: sources.policy }, null, 2) +
      '\n',
  );
  await writeFile(
    path.join(options.out, 'README.md'),
    `# TeX runtime build context

Build once: \`docker buildx build --load --tag ${options.tag} .\`

Publish the runtime to your registry, then pass its digest to the application
bundler with \`--runtime-image registry/name@sha256:...\`.
This context contains no server source. See packages/deploy/README.md in the source repository.
`,
  );
  console.log(`runtime bundle: ${options.out}`);
  await buildImage(options);
}

async function buildImage(options: BundleOptions) {
  if (options.build) {
    const args = [
      'buildx',
      'build',
      '--progress=plain',
      '--tag',
      options.tag,
      '--metadata-file',
      path.join(options.out, 'build-metadata.json'),
      options.push ? '--push' : '--load',
    ];
    if (options.platform) args.push('--platform', options.platform);
    for (const value of options.cacheFrom) args.push('--cache-from', value);
    for (const value of options.cacheTo) args.push('--cache-to', value);
    args.push(options.out);
    const started = performance.now();
    await run('docker', args);
    console.log(
      `image ${options.push ? 'published' : 'built'}: ${options.tag} (${((performance.now() - started) / 1000).toFixed(1)}s)`,
    );
  }
  if (options.save) {
    await mkdir(path.dirname(options.save), { recursive: true });
    await run('docker', ['save', '--output', options.save, options.tag]);
    console.log(`image archive: ${options.save}`);
  }
}

async function ensureSource(source: string) {
  const info = await stat(source).catch(() => null);
  if (!info?.isDirectory()) throw new Error(`server source directory not found: ${source}`);
  const goMod = await stat(path.join(source, 'go.mod')).catch(() => null);
  if (!goMod?.isFile()) throw new Error(`server source does not contain go.mod: ${source}`);
}

// Resolve existing ancestors even for an output directory that has not been
// created yet. Lexical comparison alone misses aliases through symlinks.
async function canonicalPath(value: string): Promise<string> {
  let existing = path.resolve(value);
  const missing: string[] = [];
  for (;;) {
    try {
      return path.join(await realpath(existing), ...missing.reverse());
    } catch (error) {
      if (!(error instanceof Error) || !('code' in error) || error.code !== 'ENOENT') throw error;
      const parent = path.dirname(existing);
      if (parent === existing) throw error;
      missing.push(path.basename(existing));
      existing = parent;
    }
  }
}

async function assertSeparateOutput(out: string, source: string) {
  const inside = (base: string, target: string) => {
    const relative = path.relative(base, target);
    return (
      relative === '' || (!relative.startsWith(`..${path.sep}`) && relative !== '..' && !path.isAbsolute(relative))
    );
  };
  const outputPath = await canonicalPath(out);
  const sourcePath = await canonicalPath(source);
  if (inside(outputPath, sourcePath) || inside(sourcePath, outputPath))
    throw new Error('output must not overlap source directories');
}

async function prepareOutput(out: string, force: boolean) {
  for (const directory of ['src', 'runtime', 'templates']) {
    await assertSeparateOutput(out, path.join(packageRoot, directory));
  }
  const existing = await stat(out).catch(() => null);
  if (existing) {
    const entries = existing.isDirectory() ? await readdir(out) : ['not-a-directory'];
    if (entries.length > 0 && !force)
      throw new Error(`output exists and is not empty: ${out}; pass --force to replace it`);
    await rm(out, { recursive: true, force: true });
  }
  await mkdir(out, { recursive: true });
}

type DeploymentPlan = ReturnType<typeof deploymentPlan>;

// Only the generated .env example contains credential placeholders. The JSON
// plan names required secrets without reading operator files or process.env.
function deploymentPlan(options: BundleOptions, sources: TeXLiveSources) {
  const preset = options.preset ? `preset:${options.preset}` : 'default';
  const profile = `profile:${options.profile}`;
  const source = (flag: string, base = 'default') => (options.flags.has(flag) ? `--${flag}` : base);
  const variables: Record<string, string> = {};
  const provenance: Record<string, string> = {};
  const set = (key: string, value: string | boolean, origin = 'default') => {
    variables[key] = String(value);
    provenance[key] = origin;
  };
  set('LATEXMK_AUTH_MODE', options.auth, source('auth'));
  set('LATEXMK_DATABASE_MODE', options.database, source('database'));
  if (options.flags.has('engines')) set('LATEXMK_ENGINES', options.engines, '--engines');
  set('LATEXMK_ALLOW_SHELL_ESCAPE', options.allowShellEscape, source('allow-shell-escape'));
  set('LATEXMK_COMPILE_TIMEOUT', options.compileTimeout, source('compile-timeout', preset));
  set('LATEXMK_SHUTDOWN_TIMEOUT', options.shutdownTimeout, source('shutdown-timeout'));
  set('LATEXMK_MAX_CONCURRENT_COMPILES', options.maxConcurrent, source('max-concurrent', preset));
  set('LATEXMK_MAX_QUEUED_JOBS', options.maxQueued, preset);
  set('LATEXMK_MAX_UPLOAD_BYTES', options.maxUploadBytes, preset);
  set('LATEXMK_MAX_EXPANDED_BYTES', options.maxExpandedBytes, preset);
  set('LATEXMK_MAX_ARTIFACT_BYTES', options.maxArtifactBytes, preset);
  set('LATEXMK_MAX_FILES', options.maxFiles, preset);
  set('LATEXMK_MAX_LOG_BYTES', options.maxLogBytes, preset);
  set('LATEXMK_MAX_STATE_BYTES', options.maxStateBytes, preset);
  set('LATEXMK_MAX_REALTIME_SESSIONS', options.maxRealtimeSessions, source('max-realtime-sessions'));
  set('LATEXMK_MAX_COMPILE_CACHE_BYTES', options.maxCompileCacheBytes, source('max-compile-cache-bytes'));
  set('LATEXMK_COMPILE_CACHE_RETENTION', options.compileCacheRetention, source('compile-cache-retention'));
  set('LATEXMK_RESOURCE_MODE', options.resourceMode, source('resource-mode'));
  set('LATEXMK_RESOURCE_ARCHIVE_UPLOADS', options.resourceArchiveUploads, source('resource-archive-uploads'));
  set('LATEXMK_RESOURCE_ARCHIVE_DOWNLOADS', options.resourceArchiveDownloads, source('resource-archive-downloads'));
  set('LATEXMK_REQUIRE_PINNED_INDEX', options.requirePinnedIndex, source('require-pinned-index'));
  set('LATEXMK_RESOURCE_CACHE_DIR', `${options.stateDir}/environments`, preset);
  set('LATEXMK_RESOURCE_CACHE_BYTES', options.resourceCacheBytes, source('resource-cache-bytes', preset));
  set('LATEXMK_MAX_RESOURCE_BYTES', options.maxResourceBytes, source('max-resource-bytes', preset));
  set('LATEXMK_RESOURCE_OWNER_BYTES', options.resourceOwnerBytes, source('resource-owner-bytes', preset));
  set('LATEXMK_MAX_RESOURCE_FILES', options.maxResourceFiles, source('max-resource-files', preset));
  set('LATEXMK_MAX_CONCURRENT_RESOURCE_PREPARES', options.maxResourcePrepares, source('max-resource-prepares', preset));
  set('LATEXMK_RESOURCE_PREPARE_TIMEOUT', '5m');
  set('LATEXMK_RESOURCE_RETENTION', options.blobRetention, preset);
  set('LATEXMK_RESOURCE_REGISTRY_FILE', '');
  set('LATEXMK_MAX_UPLOAD_SESSIONS', options.maxUploadSessions, preset);
  set('LATEXMK_RESULT_RETENTION', options.resultRetention, preset);
  set('LATEXMK_SNAPSHOT_RETENTION', options.snapshotRetention, preset);
  set('LATEXMK_BLOB_RETENTION', options.blobRetention, preset);
  set('LATEXMK_STATE_SWEEP_INTERVAL', options.stateSweepInterval, preset);
  set('LATEXMK_STATE_DIR', options.stateDir, preset);
  set('LATEXMK_CORS_ORIGINS', '');

  const secretVariables: string[] = [];
  if (options.auth === 'token') secretVariables.push('LATEXMK_API_TOKEN');
  if (options.auth === 'postgres') secretVariables.push('DATABASE_URL', 'LATEXMK_BOOTSTRAP_TOKEN');
  const mounts = [
    { path: '/tmp', type: 'tmpfs', options: `exec,size=${options.tmpfsSize},mode=1777`, source: preset },
    ...(options.stateVolume
      ? [{ path: options.stateDir, type: 'volume', uid: 10001, gid: 10001, source: preset }]
      : []),
  ];
  return {
    schemaVersion: 1,
    preset: options.preset || 'custom',
    image: {
      change: 'rebuild',
      profile: options.profile,
      tag: options.tag,
      runtimeImage: options.runtimeImage,
      platform: options.platform || 'host',
      texliveSources: sources,
      provenance: {
        profile: source('profile'),
        runtimeImage: source('runtime-image', profile),
        tag: source('tag'),
        platform: source('platform'),
        archiveMirrors: source('texlive-archive-mirror'),
        packageIndex: source('texlive-package-index', 'runtime-inventory'),
      },
      environment: {
        PORT: '8080',
        ...profileDefaults(options.profile),
        LATEXMK_TEMP_DIR: '/tmp',
        LATEXMK_TEXLIVE_SOURCES_FILE: '/usr/local/lib/latexmk/texlive-sources.json',
      },
    },
    provider: {
      change: 'restart',
      variables,
      provenance,
      secretVariables,
      mounts,
      database: options.auth === 'postgres' ? options.database : 'none',
      externalDatabase: options.externalDatabase,
      memoryLimit: options.memoryLimit,
      pidsLimit: options.pidsLimit,
      stopGracePeriod: options.stopGracePeriod,
      readOnlyRoot: true,
      noNewPrivileges: true,
      dropCapabilities: ['ALL'],
    },
  };
}

function renderEnv(options: BundleOptions, plan: DeploymentPlan) {
  const environment = { ...plan.image.environment, ...plan.provider.variables };
  const lines = Object.entries(environment).map(([key, value]) => `${key}=${value}`);
  if (options.auth === 'token') lines.push('LATEXMK_API_TOKEN=replace-with-a-long-random-token');
  if (options.auth === 'postgres' && options.database === 'postgres' && options.externalDatabase) {
    lines.push(
      'DATABASE_URL=postgres://latexmk:replace-with-external-secret@your-postgres-host:5432/latexmk?sslmode=require',
    );
    lines.push('LATEXMK_BOOTSTRAP_TOKEN=replace-with-a-long-random-bootstrap-token');
  }
  if (options.auth === 'postgres' && options.database === 'postgres' && !options.externalDatabase) {
    lines.push('DATABASE_URL=postgres://latexmk:replace-me@postgres:5432/latexmk?sslmode=disable');
    lines.push('LATEXMK_BOOTSTRAP_TOKEN=replace-with-a-long-random-bootstrap-token');
    lines.push('POSTGRES_PASSWORD=replace-me');
  }
  if (options.auth === 'postgres' && options.database === 'pglite') {
    lines.push('DATABASE_URL=postgres://postgres:postgres@pglite:5432/postgres?sslmode=disable');
    lines.push('LATEXMK_BOOTSTRAP_TOKEN=replace-with-a-long-random-bootstrap-token');
  }
  return `${lines.join('\n')}\n`;
}

function renderCompose(options: BundleOptions, plan: DeploymentPlan) {
  const { provider } = plan;
  const [temporary, state] = provider.mounts;
  const fullPostgres = options.auth === 'postgres' && options.database === 'postgres' && !options.externalDatabase;
  const pglite = options.auth === 'postgres' && options.database === 'pglite';
  const depends = fullPostgres
    ? '    depends_on:\n      postgres:\n        condition: service_healthy\n'
    : pglite
      ? '    depends_on:\n      pglite:\n        condition: service_started\n'
      : '';
  const database = fullPostgres
    ? `
  postgres:
    image: postgres:17-alpine
    environment:
      POSTGRES_DB: latexmk
      POSTGRES_USER: latexmk
      POSTGRES_PASSWORD: \${POSTGRES_PASSWORD}
    volumes:
      - latexmk-postgres:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U latexmk -d latexmk"]
      interval: 5s
      timeout: 3s
      retries: 20
`
    : pglite
      ? `
  pglite:
    image: node:22-bookworm-slim
    working_dir: /srv
    command: sh -c "npm install --no-save @electric-sql/pglite-socket@0.0.7 && ./node_modules/.bin/pglite-server --db=/var/lib/pglite --host=0.0.0.0 --port=5432"
    volumes:
      - latexmk-pglite:/var/lib/pglite
`
      : '';
  const volumes = [];
  if (state) volumes.push('  latexmk-state:');
  if (fullPostgres) volumes.push('  latexmk-postgres:');
  if (pglite) volumes.push('  latexmk-pglite:');
  const stateMount = state
    ? `    volumes:
      - latexmk-state:${state.path}
`
    : '';
  const volumeSection =
    volumes.length > 0
      ? `
volumes:
${volumes.join('\n')}
`
      : '';
  return `services:
  server:
    build: .
    image: ${options.tag}
${options.platform && !options.platform.includes(',') ? `    platform: ${options.platform}\n` : ''}    env_file: .env
    ports:
      - "8080:8080"
    read_only: ${provider.readOnlyRoot}
    mem_limit: ${provider.memoryLimit}
    pids_limit: ${provider.pidsLimit}
    stop_grace_period: ${provider.stopGracePeriod}
    tmpfs:
      - ${temporary.path}:${temporary.options}
    security_opt:
      - no-new-privileges:${provider.noNewPrivileges}
    cap_drop:
      - ${provider.dropCapabilities.join('\n      - ')}
${stateMount}${depends}${database}${volumeSection}`;
}

function renderReadme(options: BundleOptions, plan: DeploymentPlan) {
  return `# latexmk PaaS bundle

Profile: **${options.profile}**  
Authentication: **${options.auth}**  
Database mode: **${options.database}**  
Enabled engines: **${options.engines}**  
Deployment preset: **${options.preset || 'custom'}**

Runtime image: \`${options.runtimeImage}\`

Build the runtime separately with \`latexmk-deploy runtime-bundle --profile ${options.profile} --build\`
for local use, or supply a published digest with \`--runtime-image\` when generating this bundle.
The application Dockerfile never installs TeX packages.
It embeds \`texlive-resources/texlive-sources.json\` for ordered archive sources.
Set \`LATEXMK_TEXLIVE_SOURCES_FILE\` to another administrator-managed file to override it.
If no package index is imported here, the server uses a verified index from the
runtime inventory when available. Archive mirrors never select another package version.

## Deploying the image directly

Read \`deployment-plan.json\` before deploying. Only the image settings are built in.
The provider does not apply \`.env.example\` or Compose automatically.

1. Apply \`provider.variables\` to the service. The requested resource mode is \`${options.resourceMode}\`.
2. ${plan.provider.secretVariables.length ? `Set ${plan.provider.secretVariables.join(' and ')} through the provider secret store.` : 'Authentication is disabled. Keep the service private.'}
3. ${options.stateVolume ? `Mount persistent state at ${options.stateDir} writable by UID/GID 10001.` : 'State is ephemeral and is lost on replacement.'} Provide writable, executable \`/tmp\` and apply the limits in the plan.
4. Allow \`${options.stopGracePeriod}\` for termination so the server can drain work for \`${options.shutdownTimeout}\`.
5. Restart the service after variable or mount changes and check \`/v1/meta\`.
${options.auth === 'postgres' ? '\nAn image-only deployment needs a separate database service. Compose sidecars are absent.\n' : ''}

## Local verification

\`\`\`sh
cp .env.example .env
# Replace every placeholder before exposing the service.
docker compose up --build
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/v1/meta
\`\`\`

The container listens on \`PORT\`, writes transient workspaces under \`/tmp\` and
stores incremental source blobs plus result archives in the configured state
directory. The selected policy retains results for \`${options.resultRetention}\`,
snapshots for \`${options.snapshotRetention}\`, and unreferenced blobs for
\`${options.blobRetention}\`. The server sweeps these caches every
\`${options.stateSweepInterval}\`. It runs as an unprivileged user, ignores
project/user latexmk rc files, and disables shell escape unless explicitly enabled.

${options.stateVolume ? 'Compose mounts the state directory as a named volume.' : 'This preset keeps state in tmpfs and is intentionally ephemeral; cache reuse only lasts for the current instance.'}

${options.externalDatabase ? 'The bundle expects an external PostgreSQL service. Set DATABASE_URL to its private TLS endpoint before deployment.' : ''}

For production, pin the runtime image by digest and configure the PaaS
request timeout above the value of \`LATEXMK_COMPILE_TIMEOUT\`.
`;
}

function run(command: string, args: string[]) {
  return new Promise<void>((resolve, reject) => {
    const child = spawn(command, args, { stdio: 'inherit' });
    const interrupt = () => {
      child.kill('SIGINT');
    };
    const terminate = () => {
      child.kill('SIGTERM');
    };
    const cleanup = () => {
      process.off('SIGINT', interrupt);
      process.off('SIGTERM', terminate);
    };
    process.on('SIGINT', interrupt);
    process.on('SIGTERM', terminate);
    child.once('error', (error) => {
      cleanup();
      reject(error);
    });
    child.once('close', (code, signal) => {
      cleanup();
      if (code === 0) resolve();
      else reject(new Error(`${command} failed with ${signal ? `signal ${signal}` : `exit code ${code}`}`));
    });
  });
}

function printHelp() {
  console.log(`latexmk-deploy

Usage:
  latexmk-deploy plan [options]          Print the application plan as JSON without writing files
  latexmk-deploy bundle [options]
  latexmk-deploy runtime-bundle [options]

Options:
  --profile slim|full          TeX image profile (default: slim)
  --auth none|token|postgres   Authentication mode (default: token)
  --database postgres|pglite   PostgreSQL service type when auth is postgres
  --external-database          Do not bundle PostgreSQL; use DATABASE_URL instead
  --preset NAME                railway-serverless, lightsail-tokyo, or railway
  --out DIR                    Standalone build context
  --tag IMAGE                  Image tag used by build/Compose
  --runtime-image IMAGE        Application base (default: latexmk-runtime:PROFILE-local)
  --texlive-image IMAGE        Runtime only: digest-pinned TeX base override
  --texlive-repository URL     Runtime only: matching HTTPS TeX snapshot override
  --texlive-archive-mirror URL Ordered archive source (repeatable; both bundle modes)
  --texlive-package-index FILE Import trusted same-snapshot tlmgr dump-tlpdb output
  --texlive-package-index-sha256 HASH Required SHA-256 assertion for imported index
  --platform LIST              Docker target platform(s); multiple requires --push
  --cache-from SPEC            Buildx external cache import (repeatable)
  --cache-to SPEC              Buildx external cache export (repeatable)
  --push                      Publish image instead of loading locally; requires --build
  --engines LIST               Comma-separated server engine allowlist
  --compile-timeout DURATION   Server compile timeout
  --max-concurrent N           Maximum simultaneous compiles
  --shutdown-timeout DURATION  Total drain deadline (default: 15s)
  --max-realtime-sessions N    Shared realtime limit (default: 16, 0 disables)
  --max-compile-cache-bytes SIZE  Server auxiliary cache budget (default: 16MiB, 0 disables)
  --compile-cache-retention DURATION  Positive cache retention (default: 24h)
  --resource-mode MODE         prepare (default), existing, or disabled
  --resource-archive-uploads true|false    Allow client package archives (default: true)
  --resource-archive-downloads true|false  Allow server archive downloads (default: true)
  --require-pinned-index true|false        Require a local pinned index (default: false)
  --resource-cache-bytes SIZE  Package archive and environment cache budget
  --max-resource-bytes SIZE    Expanded resource limit per environment
  --resource-owner-bytes SIZE  Resource manifest budget per owner
  --max-resource-files N       Resource file limit per environment
  --max-resource-prepares N    Maximum simultaneous resource preparations
  --allow-shell-escape         Explicitly permit shell escape
  --build                      Run docker buildx build after bundling
  --save FILE                  Export the built image with docker save
  --server-source DIR          Override server source directory
  --force                      Replace a non-empty output directory
`);
}

main(process.argv.slice(2)).then(
  (code) => {
    process.exitCode = code;
  },
  (error: unknown) => {
    console.error(`latexmk-deploy: ${error instanceof Error ? error.message : String(error)}`);
    process.exitCode = 2;
  },
);
