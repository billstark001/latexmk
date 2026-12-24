// Package config resolves CLI options, environment variables, and project configuration.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/billstark001/latexmk/packages/cli/internal/resourcecache"
	"github.com/billstark001/latexmk/packages/shared/jsonutil"
	"github.com/billstark001/latexmk/packages/shared/protocol"
	"github.com/billstark001/latexmk/packages/shared/resources"
	"github.com/billstark001/latexmk/packages/shared/safefs"
)

const FileName = ".latexmk.json"
const UserFileName = "config.json"
const EnvFileName = ".env.latexmk"
const TokenFileName = ".latexmk-token"

const maxTokenFileSize = 64 << 10
const maxConfigFileSize = 1 << 20

type Target struct {
	Resources    []string               `json:"resources,omitempty"`
	Requires     resources.Requirements `json:"requires,omitempty"`
	Environment  string                 `json:"environment,omitempty"`
	Entry        string                 `json:"entry"`
	Engine       string                 `json:"engine,omitempty"`
	OutDir       string                 `json:"outDir,omitempty"`
	PDF          string                 `json:"pdf,omitempty"`
	PDFTemplate  string                 `json:"pdfTemplate,omitempty"`
	PDFRetention *PDFRetention          `json:"pdfRetention,omitempty"`
	IncludeFiles []string               `json:"includeFiles,omitempty"`
}

type NamingConfig struct {
	Scope    string `json:"scope,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

type PDFRetention struct {
	KeepLast *int `json:"keepLast,omitempty"`
}

type WatchConfig struct {
	Interval string `json:"interval,omitempty"`
	Debounce string `json:"debounce,omitempty"`
	MaxWait  string `json:"maxWait,omitempty"`
}

type WatchSettings struct {
	Interval time.Duration
	Debounce time.Duration
	MaxWait  time.Duration
}

type FileConfig struct {
	ResourceCache    resourcecache.Settings           `json:"resourceCache,omitempty"`
	Resources        map[string]resources.Spec        `json:"resources,omitempty"`
	ResourceOptions  resources.Options                `json:"resourceOptions,omitempty"`
	DefaultResources []string                         `json:"defaultResources,omitempty"`
	Publications     map[string]resources.Publication `json:"publications,omitempty"`
	Watch            *WatchConfig                     `json:"watch,omitempty"`
	Naming           *NamingConfig                    `json:"naming,omitempty"`
	PDFTemplate      string                           `json:"pdfTemplate,omitempty"`
	PDFRetention     *PDFRetention                    `json:"pdfRetention,omitempty"`
	tokenSource      *ValueSource
	TokenMode        string            `json:"tokenMode,omitempty"`
	TokenFile        string            `json:"tokenFile,omitempty"`
	EnvFile          *string           `json:"envFile,omitempty"`
	IgnoreFiles      []string          `json:"ignoreFiles"`
	UnmatchedGlob    string            `json:"unmatchedGlob,omitempty"`
	OutDir           string            `json:"outDir,omitempty"`
	Targets          map[string]Target `json:"targets,omitempty"`
	DefaultTarget    string            `json:"defaultTarget,omitempty"`

	Auxiliary          protocol.AuxiliaryOptions `json:"auxiliary,omitempty"`
	Server             ServerSources             `json:"server"`
	Token              string                    `json:"token,omitempty"`
	ProjectRoot        string                    `json:"projectRoot,omitempty"`
	ProjectID          string                    `json:"projectId,omitempty"`
	RootMode           string                    `json:"rootMode,omitempty"`
	UploadMode         string                    `json:"uploadMode,omitempty"`
	ManifestFile       string                    `json:"manifestFile,omitempty"`
	IncludeFiles       []string                  `json:"includeFiles,omitempty"`
	RespectGitIgnore   *bool                     `json:"respectGitignore,omitempty"`
	Engine             string                    `json:"engine,omitempty"`
	Timeout            string                    `json:"timeout,omitempty"`
	Exclude            []string                  `json:"exclude,omitempty"`
	InsecureSkipVerify bool                      `json:"insecureSkipVerify,omitempty"`
}

type Resolved struct {
	ResourceCache    resourcecache.Settings
	Resources        map[string]resources.Spec
	ResourceOptions  resources.Options
	DefaultResources []string
	Publications     map[string]resources.Publication
	Watch            WatchSettings
	Naming           NamingConfig
	PDFTemplate      string
	PDFRetention     *PDFRetention
	TokenMode        string
	TokenSource      string
	EnvPath          string
	IgnoreFiles      []string
	UnmatchedGlob    string
	OutDir           string
	Targets          map[string]Target
	DefaultTarget    string
	DenyFiles        []string
	auth             credentials

	Auxiliary          protocol.AuxiliaryOptions
	Server             string
	Token              string
	ProjectRoot        string
	ProjectID          string
	RootMode           string
	UploadMode         string
	ManifestFile       string
	IncludeFiles       []string
	RespectGitIgnore   bool
	Engine             string
	Timeout            time.Duration
	Exclude            []string
	InsecureSkipVerify bool
	ConfigPath         string
	UserConfigPath     string
}

// DefaultExcludes returns files that should not be uploaded without an
// explicit configuration override.
func DefaultExcludes() []string {
	return []string{
		".git",
		".gitignore",
		"node_modules",
		".latexmk-cache",
		"*.aux",
		"*.fdb_latexmk",
		"*.fls",
		"*.log",
		"*.synctex.gz",
		"*.xdv",
	}
}

// DefaultDeny returns local configuration and credential patterns that remain
// excluded even when a project replaces the ordinary exclude list.
func DefaultDeny() []string {
	return []string{
		FileName, ".latexmk-resources.lock.json", ".latexmk-resources.lock.json.guard",
		EnvFileName, TokenFileName, ".latexmk.env", ".latexmk-manifest", ".latexmk-cache/",
		".latexmkignore",
		".latexmk-files", ".latexmk-live/",
		".env",
		".env.*",
		"*.key",
		"*.pem",
		"*.p12",
		"*.pfx",
		"id_rsa",
		"id_ed25519",
	}
}

func load(start string, envOverride *string) (Resolved, error) {
	respectGitIgnore := true
	cfg := FileConfig{
		Watch:     &WatchConfig{Interval: "500ms", Debounce: "500ms", MaxWait: "2.5s"},
		Naming:    &NamingConfig{Scope: "invocation", TimeZone: "local"},
		TokenMode: "auto", UnmatchedGlob: "error",
		Server:           ServerSources{LiteralSource("http://127.0.0.1:8080")},
		RootMode:         "entry",
		UploadMode:       "auto",
		RespectGitIgnore: &respectGitIgnore,
		Engine:           "xelatex",
		Timeout:          "3m",
		Exclude:          DefaultExcludes(),
	}
	userDir, err := userConfigDirectory()
	if err != nil {
		return Resolved{}, err
	}
	userPath, err := findUserConfig(userDir)
	if err != nil {
		return Resolved{}, err
	}
	if userPath != "" {
		if err := mergeFile(userPath, &cfg); err != nil {
			return Resolved{}, err
		}
	}
	userToken, userTokenFile := cfg.tokenSource, cfg.TokenFile
	cfg.tokenSource, cfg.TokenFile = nil, ""

	path, err := findConfig(start)
	if err != nil {
		return Resolved{}, err
	}
	if path != "" {
		if err := mergeFile(path, &cfg); err != nil {
			return Resolved{}, err
		}
	}
	projectToken, projectTokenFile := cfg.tokenSource, cfg.TokenFile
	envPath, envValues, err := loadEnvironment(start, path, cfg.EnvFile, envOverride)
	if err != nil {
		return Resolved{}, err
	}
	lookup := func(name string) (string, bool) {
		if value, ok := os.LookupEnv(name); ok {
			return value, true
		}
		value, ok := envValues[name]
		return value, ok
	}
	get := func(name string) string {
		value, _ := lookup(name)
		return value
	}
	if value := get("LATEXMK_CLI_RESOURCE_CACHE_DIR"); value != "" {
		cfg.ResourceCache.Directory = value
	}
	if value := get("LATEXMK_CLI_RESOURCE_CACHE_BYTES"); value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil || limit <= 0 || limit > 1<<40 {
			return Resolved{}, errors.New(
				"LATEXMK_CLI_RESOURCE_CACHE_BYTES must be a positive byte count at most 1099511627776",
			)
		}
		cfg.ResourceCache.MaxBytes = limit
	}
	if value := get("LATEXMK_RESOURCE_ACQUISITION"); value != "" {
		cfg.ResourceCache.Acquisition = value
	}
	if cfg.ResourceCache.Acquisition == "" {
		cfg.ResourceCache.Acquisition = "auto"
	}
	if value := get("LATEXMK_CLI_RESOURCE_CACHE_STORAGE"); value != "" {
		cfg.ResourceCache.Storage = value
	}
	if cfg.ResourceCache.Storage == "" {
		cfg.ResourceCache.Storage = "persistent"
	}
	if err := cfg.ResourceCache.Validate(); err != nil {
		return Resolved{}, err
	}
	// Exclude known cache paths even when flags later select temporary
	// storage. Only persistent storage requires a default user cache.
	if _, cacheErr := os.UserCacheDir(); cfg.ResourceCache.Directory != "" || cacheErr == nil {
		cfg.ResourceCache.Directory, err = resourcecache.Directory(cfg.ResourceCache.Directory, "")
		if err != nil {
			return Resolved{}, fmt.Errorf("resourceCache.directory: %w", err)
		}
	}

	cfg.Exclude = mergePatterns(cfg.Exclude, DefaultDeny())

	server := strings.TrimSpace(get("LATEXMK_SERVER"))
	if server == "" {
		server, err = cfg.Server.resolve(lookup)
		if err != nil {
			return Resolved{}, err
		}
	}
	if v := get("LATEXMK_ENGINE"); v != "" {
		cfg.Engine = v
	}
	if v := get("LATEXMK_PROJECT_ID"); v != "" {
		cfg.ProjectID = v
	}
	if v := get("LATEXMK_ROOT_MODE"); v != "" {
		cfg.RootMode = v
	}
	if v := get("LATEXMK_UPLOAD_MODE"); v != "" {
		cfg.UploadMode = v
	}
	if v := get("LATEXMK_MANIFEST_FILE"); v != "" {
		cfg.ManifestFile = v
	}
	if v := get("LATEXMK_RESPECT_GITIGNORE"); v != "" {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return Resolved{}, fmt.Errorf("invalid LATEXMK_RESPECT_GITIGNORE %q: %w", v, err)
		}
		cfg.RespectGitIgnore = &parsed
	}
	if v := get("LATEXMK_SERVER_CACHE"); v != "" {
		cfg.Auxiliary.Server = v
	}
	if v := get("LATEXMK_SERVER_CACHE_TTL"); v != "" {
		cfg.Auxiliary.ServerTTL = v
	}
	if cfg.Auxiliary.Server != "" && cfg.Auxiliary.Server != "none" && cfg.Auxiliary.Server != "reuse" &&
		cfg.Auxiliary.Server != "retain" {
		return Resolved{}, errors.New("auxiliary.server must be none, retain, or reuse")
	}
	if cfg.RootMode != "entry" && cfg.RootMode != "git" {
		return Resolved{}, fmt.Errorf("invalid rootMode %q; expected entry or git", cfg.RootMode)
	}
	if cfg.UploadMode == "ignore" {
		cfg.UploadMode = "all"
	}
	if cfg.UploadMode != "auto" && cfg.UploadMode != "manifest" && cfg.UploadMode != "all" {
		return Resolved{}, fmt.Errorf("invalid uploadMode %q; expected auto, manifest, or all", cfg.UploadMode)
	}

	if v := get("LATEXMK_TOKEN_MODE"); v != "" {
		cfg.TokenMode = v
	}
	if v := get("LATEXMK_LOCAL_CACHE"); v != "" {
		cfg.Auxiliary.Local = v
	}
	if v := get("LATEXMK_UNMATCHED_GLOB"); v != "" {
		cfg.UnmatchedGlob = v
	}
	if cfg.UnmatchedGlob != "error" && cfg.UnmatchedGlob != "warn" && cfg.UnmatchedGlob != "ignore" {
		return Resolved{}, errors.New("unmatchedGlob must be error, warn, or ignore")
	}
	if cfg.Auxiliary.Local != "" && cfg.Auxiliary.Local != "none" && cfg.Auxiliary.Local != "cache" &&
		cfg.Auxiliary.Local != "output" {
		return Resolved{}, errors.New("auxiliary.local must be none, cache, or output")
	}
	if cfg.Auxiliary.ServerTTL != "" {
		ttl, err := time.ParseDuration(cfg.Auxiliary.ServerTTL)
		if err != nil || ttl <= 0 {
			return Resolved{}, errors.New("auxiliary.serverTTL must be a positive duration")
		}
	}
	timeout, err := time.ParseDuration(cfg.Timeout)
	if err != nil {
		return Resolved{}, fmt.Errorf("invalid timeout %q: %w", cfg.Timeout, err)
	}
	if timeout <= 0 {
		return Resolved{}, errors.New("timeout must be positive")
	}
	watch, err := resolveWatch(cfg.Watch, get)
	if err != nil {
		return Resolved{}, err
	}
	if cfg.Naming == nil {
		return Resolved{}, errors.New("naming must be an object")
	}
	if v := get("LATEXMK_NAME_SCOPE"); v != "" {
		cfg.Naming.Scope = v
	}
	if v := get("LATEXMK_NAME_TIMEZONE"); v != "" {
		cfg.Naming.TimeZone = v
	}
	if err := ValidateNaming(*cfg.Naming); err != nil {
		return Resolved{}, err
	}
	if err := ValidateRetention(cfg.PDFRetention); err != nil {
		return Resolved{}, err
	}
	for name, target := range cfg.Targets {
		if target.PDF != "" && target.PDFTemplate != "" {
			return Resolved{}, fmt.Errorf("target %q: pdf and pdfTemplate are mutually exclusive", name)
		}
		if err := ValidateRetention(target.PDFRetention); err != nil {
			return Resolved{}, fmt.Errorf("target %q: %w", name, err)
		}
	}

	root := cfg.ProjectRoot
	if root != "" && !filepath.IsAbs(root) {
		base := start
		if path != "" {
			base = filepath.Dir(path)
		}
		root = filepath.Join(base, root)
	}
	if root != "" {
		root, err = filepath.Abs(root)
		if err != nil {
			return Resolved{}, err
		}
	}

	resolvedRoot := ""
	if root != "" {
		resolvedRoot = filepath.Clean(root)
	}
	if err := validateResources(cfg); err != nil {
		return Resolved{}, err
	}
	respectGitIgnore = cfg.RespectGitIgnore == nil || *cfg.RespectGitIgnore
	return Resolved{
		ResourceCache:    cfg.ResourceCache,
		Resources:        cfg.Resources,
		ResourceOptions:  cfg.ResourceOptions,
		DefaultResources: cfg.DefaultResources,
		Publications:     cfg.Publications,
		Watch:            watch,
		Naming:           *cfg.Naming,
		PDFTemplate:      cfg.PDFTemplate,
		PDFRetention:     cfg.PDFRetention,
		TokenMode:        cfg.TokenMode,
		EnvPath:          envPath,
		IgnoreFiles:      cfg.IgnoreFiles,
		UnmatchedGlob:    cfg.UnmatchedGlob,
		OutDir:           cfg.OutDir,
		Targets:          cfg.Targets,
		DefaultTarget:    cfg.DefaultTarget,
		DenyFiles: []string{
			cfg.ResourceCache.Directory,
			userPath,
			filepath.Join(userDir, "token"),
			envPath,
			cfg.TokenFile,
			userTokenFile,
			projectTokenFile,
			environmentPath(get("LATEXMK_TOKEN_FILE"), envPath, "LATEXMK_TOKEN_FILE"),
		},
		auth: credentials{
			userDefaultFile: filepath.Join(userDir, "token"),
			userSource:      userToken,
			lookup:          lookup,
			userFile:        userTokenFile,
			projectSource:   projectToken,
			projectFile:     projectTokenFile,
			envToken: get(
				"LATEXMK_TOKEN",
			),
			envFile: environmentPath(get("LATEXMK_TOKEN_FILE"), envPath, "LATEXMK_TOKEN_FILE"),
			start:   start,
		},
		Auxiliary:          cfg.Auxiliary,
		Server:             server,
		Token:              cfg.Token,
		ProjectRoot:        resolvedRoot,
		ProjectID:          cfg.ProjectID,
		RootMode:           cfg.RootMode,
		UploadMode:         cfg.UploadMode,
		ManifestFile:       cfg.ManifestFile,
		IncludeFiles:       append([]string(nil), cfg.IncludeFiles...),
		RespectGitIgnore:   respectGitIgnore,
		Engine:             cfg.Engine,
		Timeout:            timeout,
		Exclude:            cfg.Exclude,
		InsecureSkipVerify: cfg.InsecureSkipVerify,
		ConfigPath:         path,
		UserConfigPath:     userPath,
	}, nil
}

func ValidateNaming(n NamingConfig) error {
	if n.Scope != "" && n.Scope != "invocation" && n.Scope != "build" {
		return errors.New("naming.scope must be invocation or build")
	}
	if n.TimeZone != "" && n.TimeZone != "local" {
		if _, err := time.LoadLocation(n.TimeZone); err != nil {
			return fmt.Errorf("invalid naming.timeZone %q: %w", n.TimeZone, err)
		}
	}
	return nil
}

func ValidateRetention(r *PDFRetention) error {
	if r != nil && r.KeepLast != nil && *r.KeepLast < 1 {
		return errors.New("pdfRetention.keepLast must be a positive integer or null (keep all)")
	}
	return nil
}

func resolveWatch(cfg *WatchConfig, get func(string) string) (WatchSettings, error) {
	if cfg == nil {
		return WatchSettings{}, errors.New("watch must be an object")
	}
	settings := WatchSettings{}
	for _, field := range []struct {
		name, env, value string
		destination      *time.Duration
		allowZero        bool
	}{
		{"interval", "LATEXMK_WATCH_INTERVAL", cfg.Interval, &settings.Interval, false},
		{"debounce", "LATEXMK_WATCH_DEBOUNCE", cfg.Debounce, &settings.Debounce, true},
		{"maxWait", "LATEXMK_WATCH_MAX_WAIT", cfg.MaxWait, &settings.MaxWait, false},
	} {
		value := field.value
		if override := get(field.env); override != "" {
			value = override
		}
		duration, err := time.ParseDuration(value)
		if err != nil || duration < 0 || (!field.allowZero && duration == 0) {
			requirement := "positive"
			if field.allowZero {
				requirement = "nonnegative"
			}
			return WatchSettings{}, fmt.Errorf("watch.%s must be a valid %s duration", field.name, requirement)
		}
		*field.destination = duration
	}
	return settings, nil
}

func mergeFile(path string, cfg *FileConfig) error {
	f, err := safefs.OpenRegularFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var rawFields map[string]json.RawMessage
	if err := jsonutil.Decode(f, maxConfigFileSize, &rawFields); err != nil {
		return fmt.Errorf("parse %s: invalid or oversized JSON configuration", path)
	}
	// encoding/json matches tagged names case-insensitively. Apply the same rule
	// to validation and presence checks, rather than letting Token bypass policy.
	fields := make(map[string]json.RawMessage, len(rawFields))
	for key, raw := range rawFields {
		lower := strings.ToLower(key)
		if _, duplicate := fields[lower]; duplicate {
			return fmt.Errorf("parse %s: duplicate configuration field %q", path, key)
		}
		fields[lower] = raw
	}
	if raw, ok := fields["token"]; ok {
		source, err := parseValueSource(raw, "token", filepath.Dir(path))
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if _, exists := fields["tokenfile"]; exists {
			return errors.New("token and tokenFile are mutually exclusive")
		}
		cfg.tokenSource = source
		cfg.TokenFile = source.File
		delete(fields, "token")
	}
	remaining, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(remaining, cfg); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if _, declared := fields["server"]; declared {
		for index := range cfg.Server {
			source := &cfg.Server[index]
			if source.File != "" && !filepath.IsAbs(source.File) {
				source.File = filepath.Join(filepath.Dir(path), source.File)
			}
		}
	}
	// Existing configurations downloaded auxiliaries and retained them in job
	// results. A local policy opts into the new independent retention semantics.
	if cfg.Auxiliary.Local == "" {
		cfg.Auxiliary.Local = "output"
		if cfg.Auxiliary.Server == "" {
			cfg.Auxiliary.Server = "retain"
		}
	}
	if _, ok := fields["outdir"]; ok && cfg.OutDir != "" && !filepath.IsAbs(cfg.OutDir) {
		cfg.OutDir = filepath.Join(filepath.Dir(path), cfg.OutDir)
	}
	if _, ok := fields["projectroot"]; ok && cfg.ProjectRoot != "" && !filepath.IsAbs(cfg.ProjectRoot) {
		cfg.ProjectRoot = filepath.Join(filepath.Dir(path), cfg.ProjectRoot)
	}
	if raw, ok := fields["targets"]; ok {
		var declared map[string]Target
		if err := json.Unmarshal(raw, &declared); err != nil {
			return err
		}
		for name := range declared {
			target := cfg.Targets[name]
			if target.Entry != "" && !filepath.IsAbs(target.Entry) {
				target.Entry = filepath.Join(filepath.Dir(path), target.Entry)
			}
			if target.OutDir != "" && !filepath.IsAbs(target.OutDir) {
				target.OutDir = filepath.Join(filepath.Dir(path), target.OutDir)
			}
			cfg.Targets[name] = target
		}
	}
	if _, ok := fields["tokenfile"]; ok && cfg.TokenFile != "" && !filepath.IsAbs(cfg.TokenFile) {
		cfg.TokenFile = filepath.Join(filepath.Dir(path), cfg.TokenFile)
	}
	if _, ok := fields["envfile"]; ok && cfg.EnvFile != nil && *cfg.EnvFile != "" && !filepath.IsAbs(*cfg.EnvFile) {
		value := filepath.Join(filepath.Dir(path), *cfg.EnvFile)
		cfg.EnvFile = &value
	}
	return nil
}

func userConfigDirectory() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		var err error
		base, err = os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("find user config directory: %w", err)
		}
	}
	return filepath.Join(base, "latexmk"), nil
}

func findUserConfig(base string) (string, error) {
	path := filepath.Join(base, UserFileName)
	st, err := os.Stat(path)
	if err == nil {
		if !st.Mode().IsRegular() {
			return "", fmt.Errorf("user config %s is not a regular file", path)
		}
		return path, nil
	}
	if os.IsNotExist(err) {
		return "", nil
	}
	return "", fmt.Errorf("stat user config %s: %w", path, err)
}

// ReadTokenFile reads one bearer token from a regular file. Leading and
// trailing whitespace is ignored to support Docker and Kubernetes secrets.
func ReadTokenFile(path string) (string, error) {
	return readValueFile(path, "token")
}

func readValueFile(path, field string) (string, error) {
	f, err := safefs.OpenRegularFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s file %s: %w", field, path, err)
	}
	defer func() { _ = f.Close() }()
	b, err := safefs.ReadLimited(f, maxTokenFileSize)
	if err != nil {
		return "", fmt.Errorf("read %s file %s (maximum %d bytes): %w", field, path, maxTokenFileSize, err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("%s file %s: %w", field, path, errEmptySource)
	}
	if strings.ContainsAny(token, "\r\n") || field == "token" && !protocol.ValidBearerToken(token) {
		return "", fmt.Errorf("%s file %s must contain exactly one value", field, path)
	}
	return token, nil
}

func mergePatterns(base, required []string) []string {
	result := append([]string{}, base...)
	seen := make(map[string]struct{}, len(result))
	for _, pattern := range result {
		seen[pattern] = struct{}{}
	}
	for _, pattern := range required {
		if _, ok := seen[pattern]; ok {
			continue
		}
		result = append(result, pattern)
		seen[pattern] = struct{}{}
	}
	return result
}

func Write(path string, cfg FileConfig) error {
	if cfg.Token != "" {
		return errors.New("token must use a file or environment source; hardcoded credentials are prohibited")
	}
	if cfg.Server == nil {
		cfg.Server = ServerSources{LiteralSource("http://127.0.0.1:8080")}
	}
	if cfg.Engine == "" {
		cfg.Engine = "xelatex"
	}
	if cfg.RootMode == "" {
		cfg.RootMode = "entry"
	}
	if cfg.UploadMode == "" {
		cfg.UploadMode = "auto"
	}
	if cfg.RespectGitIgnore == nil {
		value := true
		cfg.RespectGitIgnore = &value
	}
	if cfg.Timeout == "" {
		cfg.Timeout = "3m"
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o600)
}

func findConfig(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		candidate := filepath.Join(dir, FileName)
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// FindGitRoot returns the nearest Git work tree root above start.
func FindGitRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no Git root found from %s", start)
		}
		dir = parent
	}
}
