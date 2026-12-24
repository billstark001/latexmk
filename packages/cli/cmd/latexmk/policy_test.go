package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/billstark001/latexmk/packages/cli/internal/client"
	"github.com/billstark001/latexmk/packages/cli/internal/resourcecache"
	cliresources "github.com/billstark001/latexmk/packages/cli/internal/resources"
	"github.com/billstark001/latexmk/packages/shared/protocol"
	"github.com/billstark001/latexmk/packages/shared/resources"
)

func TestTemporaryStorageWithoutUserCacheDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData", "LATEXMK_CLI_RESOURCE_CACHE_DIR"} {
		t.Setenv(key, "")
	}
	if _, err := os.UserCacheDir(); err == nil {
		t.Skip("platform still provides a default cache directory")
	}
	writePublicationFiles(t, map[string]string{"main.tex": "source"})
	code, stdout, stderr := captureCommandOutput(t, func() int {
		return run([]string{"latexmk", "resources", "fetch", "--dry-run", "--resource-cache-storage",
			"temporary", "--json", "main.tex"})
	})
	if code != 0 {
		t.Fatalf("temporary mode required a user cache: %d %s %s", code, stdout, stderr)
	}
}

func TestWorkspaceAndArchiveStorageArguments(t *testing.T) {
	opts := compatibilityCompileSeed()
	_, err := compileTestArguments([]string{"--workspace", "fresh", "--realtime", "--server-cache", "reuse",
		"--resource-cache-storage", "temporary", "--resource-acquisition", "client"}, &opts)
	if err != nil || opts.realtimeWorkspace() != "fresh" || opts.auxiliary.Server != "reuse" ||
		opts.resourceCache.Storage != "temporary" || opts.resourceCache.Acquisition != "client" {
		t.Fatalf("portable options: %+v %v", opts, err)
	}
	opts = compatibilityCompileSeed()
	_, err = compileTestArguments([]string{"--realtime", "--server-cache", "reuse"}, &opts)
	if err != nil || opts.realtimeWorkspace() != "reuse" {
		t.Fatalf("default workspace lost checkpoint selection: %+v %v", opts, err)
	}
	for _, args := range [][]string{
		{"--workspace", "fresh"}, {"--realtime", "--workspace", "invalid"},
		{"--realtime", "--workspace", "reuse"}, {"--resource-cache-storage", "disabled"},
		{"--resource-cache-storage=", "--resource-cache-storage", "temporary"},
	} {
		opts = compatibilityCompileSeed()
		if _, err := compileTestArguments(args, &opts); err == nil {
			t.Errorf("invalid workspace/storage arguments accepted: %v", args)
		}
	}
}

func policyCapabilities(id string, isolated bool) protocol.Capabilities {
	on := protocol.Availability{State: "enabled"}
	caps := doctorTestMetadata().Capabilities
	caps.Baseline, caps.IsolatedWorkspaces, caps.Admission = id, isolated, &on
	caps.Engines = []string{"xelatex"}
	caps.Reuse = &protocol.ReuseCapabilities{Realtime: on, Portable: on, Checkpoint: on}
	if !isolated {
		caps.Reuse.Checkpoint = protocol.Availability{State: "unsupported", Code: "checkpoint_unsupported",
			Message: "workspace reuse requires an isolated runner"}
	}
	caps.Resources = &protocol.ResourceAccess{
		Policy: protocol.ResourcePolicy{Mode: "prepare"}, Environments: on, Preparation: on,
		ArchiveUploads: protocol.Availability{State: "disabled", Code: "resource_archive_uploads_disabled",
			Message: "client package archive uploads are disabled"},
		ArchiveDownloads: on, PackageIndex: on,
	}
	return caps
}

func TestDoctorUsesEffectiveModesForSelectedBaseline(t *testing.T) {
	meta := protocol.Metadata{Capabilities: policyCapabilities("image", true)}
	inventory := doctorTestInventory()
	var draining atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/meta" || r.URL.Query().Get("baseline") != "native" ||
			r.Header.Get("Authorization") != "Bearer auth" {
			t.Error("selected baseline was not requested with authentication")
		}
		native := policyCapabilities("native", false)
		if draining.Load() {
			native.Admission = &protocol.Availability{
				State:     "unavailable",
				Code:      "server_draining",
				Message:   "draining",
				Retryable: true,
			}
		}
		_ = json.NewEncoder(w).Encode(protocol.Metadata{Capabilities: native})
	}))
	defer server.Close()
	connected, err := client.New(server.URL, "auth", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	opts := compileOptions{projectRoot: t.TempDir(), engine: "xelatex", realtime: true, environment: "native",
		auxiliary: protocol.AuxiliaryOptions{Server: "reuse"}, workspace: "fresh"}
	report := diagnoseRealtime(t.Context(), connected, opts, meta, inventory, nil)
	if report.Status != "healthy" || !report.Realtime.Enabled || report.Realtime.Workspace != "fresh" ||
		report.Realtime.Reuse == nil || report.Realtime.Reuse.Checkpoint.State != "unsupported" {
		t.Fatalf("native portable reuse should work: %+v", report)
	}
	opts.workspace = "reuse"
	report = diagnoseRealtime(t.Context(), connected, opts, meta, inventory, nil)
	if report.Realtime.Enabled || report.Realtime.Supported || !hasDoctorReason(report, "checkpoint_unsupported") {
		t.Fatalf("controller capability overrode selected runtime: %+v", report)
	}
	opts.workspace = "fresh"
	draining.Store(true)
	report = diagnoseRealtime(t.Context(), connected, opts, meta, inventory, nil)
	if report.Realtime.Enabled || !hasDoctorReason(report, "server_draining") {
		t.Fatalf("draining server admitted request: %+v", report)
	}
}

func TestExistingEnvironmentUsesStrictDigestWithoutRefreshingLockOrUploading(t *testing.T) {
	env, _ := resourceArchiveCommandFixture(t)
	env.Ready = true
	root := t.TempDir()
	req := resources.ResolveRequest{Resources: env.Resources}
	normalized, err := resources.NormalizeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := resources.Hash(normalized)
	if err != nil {
		t.Fatal(err)
	}
	if err := cliresources.SavePlan(
		root,
		"",
		"default",
		resources.LockedPlan{SpecDigest: digest, Environment: env},
	); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(root, cliresources.DefaultLockFile)
	before, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	var resolves, prepares atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer auth" || r.Method != http.MethodPost {
			t.Errorf("unexpected credentials or method")
		}
		switch r.URL.Path {
		case "/v1/environments/resolve":
			resolves.Add(1)
			var got resources.ResolveRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Digest != env.Digest ||
				got.Baseline != env.Baseline.ID || len(got.Resources) != 1 {
				t.Errorf("missing strict owner-scoped selector: %+v %v", got, err)
			}
		case "/v1/environments/" + env.Digest + "/prepare":
			prepares.Add(1)
		default:
			t.Errorf("unexpected upload or negotiation: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(env)
	}))
	defer server.Close()
	connected, err := client.New(server.URL, "auth", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	opts := compileOptions{projectRoot: root, resourceCache: resourcecache.Settings{Acquisition: "client"}}
	opts.resourceOptions.LockMode = "frozen"
	caps := policyCapabilities("default", false)
	caps.Resources.Policy.Mode = "existing"
	caps.Resources.Preparation = protocol.Availability{State: "disabled", Code: "resource_preparation_disabled"}
	meta := protocol.Metadata{Capabilities: caps}
	ready, err := resolveResourceEnvironment(t.Context(), connected, opts, meta, nil, "default", req, resourcePrepare)
	after, readErr := os.ReadFile(lockPath)
	if err != nil || readErr != nil || !ready.Ready || resolves.Load() != 1 || prepares.Load() != 1 ||
		string(before) != string(after) {
		t.Fatalf("existing lock changed or required new uploads: %v %v", err, readErr)
	}
	base := compileOptions{projectRoot: root}
	var request protocol.CompileRequest
	if err := bindCompileEnvironment(t.Context(), connected, base, meta, nil, &request); err != nil ||
		request.EnvironmentDigest != "" || resolves.Load() != 1 {
		t.Fatalf("unmanaged build provisioned an environment: %+v %v", request, err)
	}
}

func TestPackChecksTargetRequirementsBeforeUploadInExistingMode(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writePublicationFiles(t, map[string]string{
		"main.tex":      "source",
		".latexmk.json": `{"targets":{"paper":{"entry":"main.tex","requires":{"tools":["bibtex"]}}}}`,
	})
	caps := policyCapabilities("default", false)
	caps.Resources.Policy.Mode = "existing"
	caps.Resources.Preparation = protocol.Availability{State: "disabled", Code: "resource_preparation_disabled"}
	var resolved atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/meta":
			_ = json.NewEncoder(w).Encode(protocol.Metadata{Capabilities: caps})
		case "/v1/environments/resolve":
			var req resources.ResolveRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
				len(req.Requires.Tools) != 1 || req.Requires.Tools[0] != "bibtex" {
				t.Errorf("missing target requirements: %+v %v", req, err)
			}
			resolved.Store(true)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write(
				[]byte(
					`{"error":"no ready environment","state":"disabled","code":"resource_preparation_disabled","retryable":false}`,
				),
			)
		default:
			t.Errorf("unexpected request before requirements were met: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	code, stdout, stderr := captureCommandOutput(t, func() int {
		return run([]string{"latexmk", "pack", "--target", "paper", "--verify", "--server", server.URL, "--json"})
	})
	if code != 1 || !resolved.Load() || !strings.Contains(stdout, "resource_preparation_disabled") {
		t.Fatalf("pack bypassed requirements: %d %s %s", code, stdout, stderr)
	}
}

func TestSelectedBaselineRejectsCheckpointBeforePackageAndSourceUploads(t *testing.T) {
	env, _ := resourceArchiveCommandFixture(t)
	env.Baseline.ID = "native"
	env.Digest, _ = resources.EnvironmentDigest(env)
	root := t.TempDir()
	var queried atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/environments/resolve":
			_ = json.NewEncoder(w).Encode(env)
		case "/v1/meta":
			if r.URL.Query().Get("baseline") != "native" || r.Header.Get("Authorization") != "Bearer auth" {
				t.Error("selected baseline was not requested with authentication")
			}
			queried.Store(true)
			_ = json.NewEncoder(w).Encode(protocol.Metadata{Capabilities: policyCapabilities("native", false)})
		default:
			t.Errorf("unexpected upload or preparation: %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL, "auth", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	opts := compileOptions{projectRoot: root, engine: "xelatex", environment: "native", realtime: true,
		auxiliary: protocol.AuxiliaryOptions{Server: "reuse"}}
	request := requestFromOptions(opts)
	err = bindCompileEnvironment(
		t.Context(),
		c,
		opts,
		protocol.Metadata{Capabilities: policyCapabilities("image", true)},
		&cliresources.Captured{Resources: env.Resources},
		&request,
	)
	var failure *protocol.Availability
	if !errors.As(err, &failure) || failure.Code != "checkpoint_unsupported" || !queried.Load() {
		t.Fatalf("unexpected rejection: %v", err)
	}
	code, details, retry, _ := classifyAgentError(err)
	if code != "unsupported_capability" || details["state"] != "unsupported" || retry {
		t.Fatalf("unstructured preflight error: %s %+v", code, details)
	}
	if _, err := os.Stat(filepath.Join(root, cliresources.DefaultLockFile)); !os.IsNotExist(err) {
		t.Fatal("unsuccessful compile created a lock")
	}
}

func TestArchiveUploadPolicyAndStructuredHTTPFailures(t *testing.T) {
	caps := policyCapabilities("default", false)
	env, _ := resourceArchiveCommandFixture(t)
	opts := compileOptions{resourceCache: resourcecache.Settings{Storage: "temporary", Acquisition: "client"}}
	err := preparePackageArchives(t.Context(), nil, opts, protocol.Metadata{Capabilities: caps}, env)
	var access *protocol.Availability
	if !errors.As(err, &access) || access.Code != "resource_archive_uploads_disabled" {
		t.Fatalf("missing archive upload policy decision: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(
			[]byte(
				`{"error":"operator disabled sessions","state":"disabled","code":"realtime_disabled","retryable":false}`,
			),
		)
	}))
	defer server.Close()
	c, err := client.New(server.URL, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CreateSession(t.Context(), protocol.SessionRequest{})
	code, details, retry, _ := classifyAgentError(err)
	if code != "unsupported_capability" || details["state"] != "disabled" ||
		details["serverCode"] != "realtime_disabled" || retry || !permanentLiveError(err) {
		t.Fatalf("mistook policy failure for authentication: %s %+v %v", code, details, err)
	}
	if strings.Contains(err.Error(), "retryable") {
		t.Fatal("raw error payload leaked")
	}
}
