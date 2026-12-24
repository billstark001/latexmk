// Package config loads and validates the compiler service configuration.
package config

import (
	"fmt"
	"math"
	"math/big"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/billstark001/latexmk/packages/shared/engine"
	"github.com/billstark001/latexmk/packages/shared/protocol"
	sharedresources "github.com/billstark001/latexmk/packages/shared/resources"
	"github.com/billstark001/latexmk/packages/shared/safefs"
)

type Config struct {
	ResourcePolicy                protocol.ResourcePolicy
	ResourceCacheDir              string
	ResourceRegistryFile          string
	ResourceInventoryDir          string
	ResourceSourcePolicy          *sharedresources.SourcePolicy
	ResourcePackageIndex          *sharedresources.PinnedPackageIndex
	MaxResourceBytes              int64
	MaxResourceFiles              int
	ResourceCacheBytes            int64
	ResourceOwnerBytes            int64
	MaxResourceEnvironments       int
	MaxConcurrentResourcePrepares int
	ResourcePrepareTimeout        time.Duration
	ResourceRetention             time.Duration
	MaxRealtimeRevisionRate       int
	RunnerNamespace               string
	MaxRealtimeSessions           int
	MaxRealtimeSessionsPerOwner   int
	RealtimeSessionTTL            time.Duration
	RunnerImage                   string
	RunnerMemoryBytes             int64
	RunnerWorkspaceBytes          int64
	RunnerPIDs                    int
	RunnerCPUs                    int

	CompileCacheRetention time.Duration
	MaxCompileCacheBytes  int64
	CompileCacheEpoch     string
	Addr                  string
	AuthMode              string
	APIToken              string
	BootstrapToken        string
	DatabaseURL           string
	ImageProfile          string
	Engines               []string
	AllowShellEscape      bool
	EnableLegacyCompile   bool
	CompileTimeout        time.Duration
	ShutdownTimeout       time.Duration
	MaxUploadBytes        int64
	MaxExpandedBytes      int64
	MaxArtifactBytes      int64
	MaxFiles              int
	MaxConcurrentCompiles int
	MaxQueuedJobs         int
	MaxLogBytes           int64
	MaxStateBytes         int64
	MaxUploadSessions     int
	ResultRetention       time.Duration
	SnapshotRetention     time.Duration
	BlobRetention         time.Duration
	StateSweepInterval    time.Duration
	TempDir               string
	StateDir              string
	DatabaseMode          string
	CORSOrigins           []string
}

// CompileCacheMetadataBytes reserves room for the source manifest alongside
// base64-encoded auxiliary files in a serialized compile-cache record.
const CompileCacheMetadataBytes = 16 << 20

// RunnerEntryMultiplier budgets source, build and checkpoint entries per file.
const RunnerEntryMultiplier = 3

// RunnerExtraEntries reserves worker metadata, home and transport directories.
const RunnerExtraEntries = 100

// CheckpointArchiveOverheadBytes reserves compressed transport space beyond the
// checkpoint's raw-file budget. Exceeding it produces a cold next attempt.
const CheckpointArchiveOverheadBytes = 1 << 20

// Load reads startup configuration from the environment, resolves the optional
// token file, and validates all resource and authentication settings.
func Load() (Config, error) {
	allowShellEscape, err := envBool("LATEXMK_ALLOW_SHELL_ESCAPE", false)
	if err != nil {
		return Config{}, err
	}
	enableLegacyCompile, err := envBool("LATEXMK_ENABLE_LEGACY_COMPILE", false)
	if err != nil {
		return Config{}, err
	}
	compileTimeout, err := envDuration("LATEXMK_COMPILE_TIMEOUT", 2*time.Minute)
	if err != nil {
		return Config{}, err
	}
	shutdownTimeout, err := envDuration("LATEXMK_SHUTDOWN_TIMEOUT", 15*time.Second)
	if err != nil {
		return Config{}, err
	}
	maxUploadBytes, err := envBytes("LATEXMK_MAX_UPLOAD_BYTES", 64<<20)
	if err != nil {
		return Config{}, err
	}
	maxExpandedBytes, err := envBytes("LATEXMK_MAX_EXPANDED_BYTES", 256<<20)
	if err != nil {
		return Config{}, err
	}
	maxArtifactBytes, err := envBytes("LATEXMK_MAX_ARTIFACT_BYTES", 128<<20)
	if err != nil {
		return Config{}, err
	}
	maxFiles, err := envInt("LATEXMK_MAX_FILES", 10_000)
	if err != nil {
		return Config{}, err
	}
	maxConcurrent, err := envInt("LATEXMK_MAX_CONCURRENT_COMPILES", max(1, runtime.NumCPU()/2))
	if err != nil {
		return Config{}, err
	}
	maxLogBytes, err := envBytes("LATEXMK_MAX_LOG_BYTES", 8<<20)
	if err != nil {
		return Config{}, err
	}
	maxQueuedJobs, err := envInt("LATEXMK_MAX_QUEUED_JOBS", 100)
	if err != nil {
		return Config{}, err
	}
	maxStateBytes, err := envBytes("LATEXMK_MAX_STATE_BYTES", 2<<30)
	if err != nil {
		return Config{}, err
	}
	maxUploadSessions, err := envInt("LATEXMK_MAX_UPLOAD_SESSIONS", 64)
	if err != nil {
		return Config{}, err
	}
	resultRetention, err := envDuration("LATEXMK_RESULT_RETENTION", 7*24*time.Hour)
	if err != nil {
		return Config{}, err
	}
	snapshotRetention, err := envDuration("LATEXMK_SNAPSHOT_RETENTION", 7*24*time.Hour)
	if err != nil {
		return Config{}, err
	}
	blobRetention, err := envDuration("LATEXMK_BLOB_RETENTION", 7*24*time.Hour)
	if err != nil {
		return Config{}, err
	}
	stateSweepInterval, err := envDuration("LATEXMK_STATE_SWEEP_INTERVAL", time.Hour)
	if err != nil {
		return Config{}, err
	}
	cacheRetention, err := envDuration("LATEXMK_COMPILE_CACHE_RETENTION", 24*time.Hour)
	if err != nil {
		return Config{}, err
	}
	var cacheBytes int64
	if strings.TrimSpace(os.Getenv("LATEXMK_MAX_COMPILE_CACHE_BYTES")) != "0" {
		cacheBytes, err = envBytes("LATEXMK_MAX_COMPILE_CACHE_BYTES", 16<<20)
		if err != nil {
			return Config{}, err
		}
	}
	maxSessions := 0
	if strings.TrimSpace(os.Getenv("LATEXMK_MAX_REALTIME_SESSIONS")) != "0" {
		maxSessions, err = envInt("LATEXMK_MAX_REALTIME_SESSIONS", 16)
		if err != nil {
			return Config{}, err
		}
	}
	revisionRate, err := envInt("LATEXMK_MAX_REALTIME_REVISION_RATE", 5)
	if err != nil {
		return Config{}, err
	}
	ownerSessions, err := envInt("LATEXMK_MAX_REALTIME_SESSIONS_PER_OWNER", 4)
	if err != nil {
		return Config{}, err
	}
	sessionTTL, err := envDuration("LATEXMK_REALTIME_SESSION_TTL", 10*time.Minute)
	if err != nil {
		return Config{}, err
	}
	runnerMemory, err := envBytes("LATEXMK_RUNNER_MEMORY_BYTES", 1<<30)
	if err != nil {
		return Config{}, err
	}
	runnerWorkspace, err := envBytes("LATEXMK_RUNNER_WORKSPACE_BYTES", 512<<20)
	if err != nil {
		return Config{}, err
	}
	runnerPIDs, err := envInt("LATEXMK_RUNNER_PIDS", 128)
	if err != nil {
		return Config{}, err
	}
	runnerCPUs, err := envInt("LATEXMK_RUNNER_CPUS", 2)
	if err != nil {
		return Config{}, err
	}
	apiToken, err := loadAPIToken()
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		MaxRealtimeRevisionRate:     revisionRate,
		MaxRealtimeSessions:         maxSessions,
		MaxRealtimeSessionsPerOwner: ownerSessions,
		RealtimeSessionTTL:          sessionTTL,
		RunnerImage:                 strings.TrimSpace(os.Getenv("LATEXMK_RUNNER_IMAGE")),
		RunnerNamespace:             strings.TrimSpace(os.Getenv("LATEXMK_RUNNER_NAMESPACE")),
		RunnerMemoryBytes:           runnerMemory,
		RunnerWorkspaceBytes:        runnerWorkspace,
		RunnerPIDs:                  runnerPIDs,
		RunnerCPUs:                  runnerCPUs,
		CompileCacheRetention:       cacheRetention,
		MaxCompileCacheBytes:        cacheBytes,
		CompileCacheEpoch:           os.Getenv("LATEXMK_COMPILE_CACHE_EPOCH"),
		Addr:                        ":" + env("PORT", "8080"),
		AuthMode:                    env("LATEXMK_AUTH_MODE", "token"),
		APIToken:                    apiToken,
		BootstrapToken:              os.Getenv("LATEXMK_BOOTSTRAP_TOKEN"),
		DatabaseURL:                 os.Getenv("DATABASE_URL"),
		ImageProfile:                env("LATEXMK_IMAGE_PROFILE", "development"),
		Engines:                     splitCSV(env("LATEXMK_ENGINES", "xelatex,lualatex,pdflatex")),
		AllowShellEscape:            allowShellEscape,
		EnableLegacyCompile:         enableLegacyCompile,
		CompileTimeout:              compileTimeout,
		ShutdownTimeout:             shutdownTimeout,
		MaxUploadBytes:              maxUploadBytes,
		MaxExpandedBytes:            maxExpandedBytes,
		MaxArtifactBytes:            maxArtifactBytes,
		MaxFiles:                    maxFiles,
		MaxConcurrentCompiles:       maxConcurrent,
		MaxQueuedJobs:               maxQueuedJobs,
		MaxLogBytes:                 maxLogBytes,
		MaxStateBytes:               maxStateBytes,
		MaxUploadSessions:           maxUploadSessions,
		ResultRetention:             resultRetention,
		SnapshotRetention:           snapshotRetention,
		BlobRetention:               blobRetention,
		StateSweepInterval:          stateSweepInterval,
		TempDir:                     os.Getenv("LATEXMK_TEMP_DIR"),
		StateDir:                    env("LATEXMK_STATE_DIR", "/tmp/latexmk-state"),
		DatabaseMode:                env("LATEXMK_DATABASE_MODE", "postgres"),
		CORSOrigins:                 splitCSV(os.Getenv("LATEXMK_CORS_ORIGINS")),
	}
	if v := os.Getenv("LATEXMK_ADDR"); v != "" {
		cfg.Addr = v
	}
	if err := loadResourceConfig(&cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func loadAPIToken() (string, error) {
	token := os.Getenv("LATEXMK_API_TOKEN")
	path := os.Getenv("LATEXMK_API_TOKEN_FILE")
	if token != "" && path != "" {
		return "", fmt.Errorf("set only one of LATEXMK_API_TOKEN and LATEXMK_API_TOKEN_FILE")
	}
	if path == "" {
		return token, nil
	}
	f, err := safefs.OpenRegularFile(path)
	if err != nil {
		return "", fmt.Errorf("read LATEXMK_API_TOKEN_FILE: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := safefs.ReadLimited(f, 64<<10)
	if err != nil {
		return "", fmt.Errorf("read LATEXMK_API_TOKEN_FILE: %w", err)
	}
	token = strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("LATEXMK_API_TOKEN_FILE is empty")
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", fmt.Errorf("LATEXMK_API_TOKEN_FILE must contain one token")
	}
	return token, nil
}

// Validate checks a complete configuration, including isolated-runner settings.
// Compile-cache bytes and realtime session count may be zero to disable them.
func (c Config) Validate() error {
	if c.MaxResourceBytes < 0 || c.MaxResourceFiles < 0 || c.ResourceCacheBytes < 0 || c.ResourceOwnerBytes < 0 ||
		c.MaxResourceEnvironments < 0 || c.MaxConcurrentResourcePrepares < 0 || c.ResourcePrepareTimeout < 0 || c.ResourceRetention < 0 {
		return fmt.Errorf("resource environment limits cannot be negative")
	}
	if c.MaxResourceBytes > (math.MaxInt64-1)/8 || c.ResourceCacheBytes > math.MaxInt64/2 ||
		c.MaxResourceFiles > 1_000_000 {
		return fmt.Errorf("resource environment limits overflow transport budgets")
	}
	if c.MaxResourceBytes > 0 && ((c.ResourceCacheBytes > 0 && c.ResourceCacheBytes < c.MaxResourceBytes) ||
		(c.ResourceOwnerBytes > 0 && c.ResourceOwnerBytes < c.MaxResourceBytes)) {
		return fmt.Errorf("resource cache and owner limits must cover one environment")
	}
	if c.MaxRealtimeSessions < 0 || c.RealtimeSessionTTL <= 0 || c.RunnerPIDs <= 0 || c.RunnerCPUs <= 0 ||
		c.RunnerMemoryBytes <= 0 ||
		c.RunnerWorkspaceBytes <= 0 ||
		c.MaxRealtimeRevisionRate <= 0 ||
		c.MaxRealtimeSessionsPerOwner <= 0 {
		return fmt.Errorf("realtime session and runner limits must be positive")
	}
	if c.RunnerImage != "" &&
		(len(c.RunnerNamespace) < 8 || len(c.RunnerNamespace) > 64 || strings.Trim(c.RunnerNamespace, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "") {
		return fmt.Errorf("LATEXMK_RUNNER_NAMESPACE must be a unique 8-64 character lowercase identifier")
	}
	if c.RunnerImage != "" && !validRunnerImage(c.RunnerImage) {
		return fmt.Errorf("LATEXMK_RUNNER_IMAGE must be an immutable sha256 image reference")
	}

	if c.RunnerImage != "" && c.CompileTimeout < time.Millisecond {
		return fmt.Errorf("isolated runner compile timeout must be at least 1ms")
	}
	if c.RunnerImage != "" && (c.EnableLegacyCompile || c.AllowShellEscape) {
		return fmt.Errorf("isolated runner requires legacy synchronous compilation and shell escape to be disabled")
	}
	switch c.AuthMode {
	case "none":
	case "token":
		if len(c.APIToken) < 24 || !protocol.ValidBearerToken(c.APIToken) {
			return fmt.Errorf(
				"LATEXMK_API_TOKEN must contain at least 24 characters without whitespace or controls for token auth",
			)
		}
	case "postgres", "database":
		if c.DatabaseURL == "" {
			return fmt.Errorf("DATABASE_URL is required for postgres auth")
		}
		if len(c.BootstrapToken) < 24 || !protocol.ValidBearerToken(c.BootstrapToken) {
			return fmt.Errorf(
				"LATEXMK_BOOTSTRAP_TOKEN must contain at least 24 characters without whitespace or controls for postgres auth",
			)
		}
	default:
		return fmt.Errorf("unsupported auth mode %q", c.AuthMode)
	}
	if len(c.Engines) == 0 {
		return fmt.Errorf("at least one engine must be enabled")
	}
	for _, e := range c.Engines {
		if _, err := engine.Default.Lookup(e); err != nil {
			return fmt.Errorf("configured engine: %w", err)
		}
	}
	if c.CompileCacheRetention < 0 || c.MaxCompileCacheBytes < 0 {
		return fmt.Errorf("compile cache limits cannot be negative")
	}
	// Derived envelopes double these budgets, and bounded readers need one
	// additional byte to detect excess content without overflowing int64.
	if c.MaxCompileCacheBytes > (math.MaxInt64-CompileCacheMetadataBytes-1)/2 {
		return fmt.Errorf("LATEXMK_MAX_COMPILE_CACHE_BYTES is too large for its serialized envelope")
	}
	if c.RunnerWorkspaceBytes > (math.MaxInt64-1)/2 {
		return fmt.Errorf("LATEXMK_RUNNER_WORKSPACE_BYTES is too large for its transport envelope")
	}
	if c.CompileTimeout <= 0 || c.ShutdownTimeout <= 0 || c.MaxUploadBytes <= 0 || c.MaxExpandedBytes <= 0 ||
		c.MaxArtifactBytes <= 0 ||
		c.MaxFiles <= 0 ||
		c.MaxConcurrentCompiles <= 0 ||
		c.MaxQueuedJobs <= 0 ||
		c.MaxLogBytes <= 0 ||
		c.MaxStateBytes <= 0 ||
		c.MaxUploadSessions <= 0 ||
		c.ResultRetention <= 0 ||
		c.SnapshotRetention <= 0 ||
		c.BlobRetention <= 0 ||
		c.StateSweepInterval <= 0 {
		return fmt.Errorf("resource limits must be positive")
	}
	if c.MaxQueuedJobs > math.MaxInt/2 {
		return fmt.Errorf("LATEXMK_MAX_QUEUED_JOBS is too large for its dispatch queue")
	}
	if c.MaxFiles > (math.MaxInt-RunnerExtraEntries)/RunnerEntryMultiplier {
		return fmt.Errorf("LATEXMK_MAX_FILES is too large for its runner entry budget")
	}
	if c.MaxExpandedBytes < c.MaxUploadBytes {
		return fmt.Errorf("LATEXMK_MAX_EXPANDED_BYTES must be at least LATEXMK_MAX_UPLOAD_BYTES")
	}
	if c.StateDir == "" {
		return fmt.Errorf("LATEXMK_STATE_DIR is required")
	}
	if _, err := c.ResourceDirectory(); err != nil {
		return err
	}
	if c.DatabaseMode != "postgres" && c.DatabaseMode != "pglite" {
		return fmt.Errorf("LATEXMK_DATABASE_MODE must be postgres or pglite")
	}
	for _, origin := range c.CORSOrigins {
		if !validOrigin(origin) {
			return fmt.Errorf("LATEXMK_CORS_ORIGINS contains invalid exact origin %q", origin)
		}
	}
	return nil
}

// EngineAllowed reports whether the exact registered name is enabled.
func (c Config) EngineAllowed(engine string) bool {
	for _, e := range c.Engines {
		if e == engine {
			return true
		}
	}
	return false
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func envBool(name string, fallback bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false: %w", name, err)
	}
	return parsed, nil
}

func envInt(name string, fallback int) (int, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(v)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return parsed, nil
}

func envDuration(name string, fallback time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(v)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive Go duration", name)
	}
	return parsed, nil
}

// A bounded decimal mantissa/exponent avoids excessive big-number allocation.
const maxByteValueDigits = 128

var decimalByteValue = regexp.MustCompile(`^[+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
var byteUnits = [...]struct {
	suffix     string
	multiplier int64
}{
	{"gib", 1 << 30}, {"gb", 1000 * 1000 * 1000}, {"mib", 1 << 20}, {"mb", 1000 * 1000}, {"kib", 1 << 10}, {"kb", 1000},
}

func envBytes(name string, fallback int64) (int64, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	size, ok := parseByteSize(value)
	if !ok {
		return 0, fmt.Errorf("%s must be a positive byte size", name)
	}
	return size, nil
}

func parseByteSize(value string) (int64, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, unit := range byteUnits {
		if strings.HasSuffix(value, unit.suffix) {
			return decimalBytes(strings.TrimSpace(strings.TrimSuffix(value, unit.suffix)), unit.multiplier)
		}
	}
	size, err := strconv.ParseInt(value, 10, 64)
	return size, err == nil && size > 0
}

// Scale an exact decimal before discarding fractional bytes. Float64 rounding
// can otherwise admit a sub-byte value or change integer budgets above 2^53.
func decimalBytes(value string, multiplier int64) (int64, bool) {
	if len(value) > maxByteValueDigits || !decimalByteValue.MatchString(value) {
		return 0, false
	}
	if i := strings.IndexAny(value, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(value[i+1:])
		if err != nil || exponent < -maxByteValueDigits || exponent > maxByteValueDigits {
			return 0, false
		}
	}
	amount, ok := new(big.Rat).SetString(value)
	if !ok {
		return 0, false
	}
	amount.Mul(amount, big.NewRat(multiplier, 1))
	if amount.Cmp(big.NewRat(1, 1)) < 0 || amount.Cmp(big.NewRat(math.MaxInt64, 1)) > 0 {
		return 0, false
	}
	whole := new(big.Int).Quo(amount.Num(), amount.Denom())
	return whole.Int64(), true
}

func splitCSV(value string) []string {
	var out []string
	seen := map[string]bool{}
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" && !seen[item] {
			out = append(out, item)
			seen[item] = true
		}
	}
	return out
}

func validOrigin(value string) bool {
	if value == "" || value == "*" {
		return false
	}
	u, err := url.ParseRequestURI(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery ||
		u.RawQuery != "" ||
		strings.Contains(value, "#") ||
		u.Fragment != "" {
		return false
	}
	return u.Path == ""
}

func validRunnerImage(value string) bool {
	parts := strings.Split(value, "@sha256:")
	if len(parts) != 2 || parts[0] == "" || len(parts[1]) != 64 {
		return false
	}
	for _, c := range parts[0] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._/:-", c)) {
			return false
		}
	}
	for _, c := range parts[1] {
		if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
