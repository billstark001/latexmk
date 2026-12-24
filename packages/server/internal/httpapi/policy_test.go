package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/billstark001/latexmk/packages/server/internal/auth"
	"github.com/billstark001/latexmk/packages/server/internal/compile"
	"github.com/billstark001/latexmk/packages/server/internal/config"
	"github.com/billstark001/latexmk/packages/server/internal/jobs"
	"github.com/billstark001/latexmk/packages/server/internal/project"
	"github.com/billstark001/latexmk/packages/server/internal/resources"
	"github.com/billstark001/latexmk/packages/shared/protocol"
	model "github.com/billstark001/latexmk/packages/shared/resources"
)

func policyServer(t *testing.T, available bool, configure func(*config.Config)) *Server {
	t.Helper()
	cfg := config.Config{
		AuthMode: "none", StateDir: t.TempDir(), TempDir: t.TempDir(), ResourceInventoryDir: t.TempDir(),
		Engines: []string{"xelatex"}, MaxFiles: 10, MaxUploadBytes: 8192, MaxExpandedBytes: 8192,
		MaxStateBytes: 1 << 20, MaxArtifactBytes: 8192, MaxLogBytes: 8192, MaxConcurrentCompiles: 1,
		MaxQueuedJobs: 2, CompileTimeout: 5 * time.Second, MaxRealtimeSessions: 3,
		RealtimeSessionTTL: time.Minute, MaxCompileCacheBytes: 4096, CompileCacheRetention: time.Hour,
	}
	configure(&cfg)
	projects, err := project.New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var manager *resources.Manager
	if available {
		manager, err = resources.New(cfg, protocol.Metadata{})
		if err != nil {
			t.Fatal(err)
		}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runner := compile.NewRunner(cfg)
	queue := jobs.New(cfg, protocol.Metadata{}, runner, projects, nil, manager, logger)
	return New(cfg, protocol.Metadata{}, runner, auth.New(cfg, nil), nil, projects, queue, manager, logger)
}

func policyCall(t *testing.T, s *Server, method, route string, input any, status int, output any) []byte {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, route, bytes.NewReader(payload))
	resp := httptest.NewRecorder()
	s.Handler().ServeHTTP(resp, r)
	if resp.Code != status {
		t.Fatalf("%s %s = %d want %d: %s", method, route, resp.Code, status, resp.Body)
	}
	if output != nil {
		if err := json.Unmarshal(resp.Body.Bytes(), output); err != nil {
			t.Fatalf("decode %s: %v", route, err)
		}
	}
	for _, private := range []string{s.cfg.StateDir, s.cfg.ResourceInventoryDir, s.cfg.ResourceRegistryFile, s.cfg.APIToken} {
		if private != "" && strings.Contains(resp.Body.String(), private) {
			t.Fatalf("leaked server data in %s", route)
		}
	}
	return resp.Body.Bytes()
}

func checkDecision(t *testing.T, s *Server, method, route string, body any, status int, want protocol.Availability) {
	t.Helper()
	var response struct {
		Error     string
		State     string
		Code      string
		Retryable *bool
	}
	policyCall(t, s, method, route, body, status, &response)
	if want.Err() == nil || response.Code == "" || response.Code != want.Code || response.State != want.State ||
		response.Error != want.Message || response.Retryable == nil || *response.Retryable != want.Retryable {
		t.Fatalf("%s: %+v disagrees with discovery %+v", route, response, want)
	}
}

func sessionRequest() protocol.SessionRequest {
	return protocol.SessionRequest{
		ProjectID:      "paper",
		Workspace:      "fresh",
		IdempotencyKey: "session-policy-00001",
		Request: protocol.CompileRequest{
			ProtocolVersion: protocol.Version,
			Entry:           "main.tex",
			Engine:          "xelatex",
			Interaction:     "nonstopmode",
			Auxiliary:       protocol.AuxiliaryOptions{Server: "reuse"},
		},
	}
}

func TestPolicyDiscoveryAndAdmission(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		available bool
		status    int
	}{
		{"prepare", true, 200}, {"prepare", false, 503}, {"existing", true, 200}, {"disabled", true, 403},
	} {
		t.Run(tc.mode+http.StatusText(tc.status), func(t *testing.T) {
			s := policyServer(t, tc.available, func(c *config.Config) {
				c.ResourcePolicy = protocol.ResourcePolicy{Mode: tc.mode, RequirePinnedIndex: true}
				c.MaxRealtimeSessions = 0
				c.MaxCompileCacheBytes = 0
			})
			var meta protocol.Metadata
			policyCall(t, s, "GET", "/v1/meta", nil, 200, &meta)
			c := meta.Capabilities
			if c.ResourceEnvironments != (tc.status == 200) || c.ResourceArchiveUploads || c.CompileCache ||
				c.RealtimeSessions {
				t.Fatal(c)
			}
			checkDecision(t, s, "POST", "/v1/sessions", sessionRequest(), 403, c.Reuse.Realtime)
			plan := protocol.UploadPlanRequest{Request: sessionRequest().Request}
			checkDecision(t, s, "POST", "/v1/uploads/plans", plan, 403, c.Reuse.Portable)
			if tc.status != 200 {
				checkDecision(t, s, "GET", "/v1/environments", nil, tc.status, c.Resources.Environments)
				return
			}
			archiveRoute := "/v1/environments/" + strings.Repeat("a", 64) + "/package-archives"
			checkDecision(t, s, "GET", archiveRoute, nil, 403, c.Resources.ArchiveUploads)
			if tc.mode == "existing" {
				spec := model.ResolveRequest{}
				checkDecision(t, s, "POST", "/v1/environments/resolve", spec, 403, c.Resources.Preparation)
			}
		})
	}
}

func TestSelectedBaselineReportsAndEnforcesItsOwnRunner(t *testing.T) {
	s := policyServer(t, true, func(c *config.Config) {
		c.RunnerImage = "base@sha256:" + strings.Repeat("a", 64)
		c.ResourceRegistryFile = filepath.Join(t.TempDir(), "registry.json")
		data := `{"default":"alternate","baselines":[{"id":"alternate","image":"custom@sha256:` +
			strings.Repeat("b", 64) + `","engines":["pdflatex"]}]}`
		if err := os.WriteFile(c.ResourceRegistryFile, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	})
	var meta protocol.Metadata
	policyCall(t, s, "GET", "/v1/meta", nil, 200, &meta)
	if meta.Capabilities.Baseline != "default" || len(meta.Capabilities.Engines) != 1 ||
		meta.Capabilities.Engines[0] != "xelatex" {
		t.Fatal(meta.Capabilities)
	}
	policyCall(t, s, "GET", "/v1/meta?baseline=alternate", nil, 200, &meta)
	c := meta.Capabilities
	if c.Baseline != "alternate" || len(c.Engines) != 1 || c.Engines[0] != "pdflatex" || !c.IsolatedWorkspaces ||
		c.Reuse.Checkpoint.Err() != nil || c.Resources.PackageIndex.State != "unsupported" ||
		c.MaxCompileCacheBytes != 4096 || c.MaxRealtimeSessions != 3 {
		t.Fatalf("%+v", c)
	}
	// Existing clients use a strict decoder. Policy and readiness belong on
	// metadata, outside the baseline inventory and its content identity.
	body := policyCall(t, s, "GET", "/v1/environments", nil, 200, nil)
	var inventory struct {
		Default   string           `json:"default"`
		Baselines []model.Baseline `json:"baselines"`
	}
	if err := decodeStrictJSON(bytes.NewReader(body), 1<<20, &inventory); err != nil {
		t.Fatal(err)
	}
	if inventory.Default != "alternate" || len(inventory.Baselines) != 2 {
		t.Fatal(inventory)
	}
	var env model.Environment
	policyCall(t, s, "POST", "/v1/environments/resolve", model.ResolveRequest{Baseline: "alternate"}, 200, &env)
	policyCall(t, s, "POST", "/v1/environments/"+env.Digest+"/prepare", nil, 200, &env)
	req := sessionRequest()
	req.Request.EnvironmentDigest = env.Digest
	req.Workspace = "reuse"
	var denied struct{ Code string }
	policyCall(t, s, "POST", "/v1/sessions", req, 403, &denied)
	if denied.Code != "engine_disabled" {
		t.Fatal(denied)
	}
	req.Request.Engine = "pdflatex"
	policyCall(t, s, "POST", "/v1/sessions", req, 201, nil)
	policyCall(t, s, "GET", "/v1/meta?baseline=unknown", nil, 404, nil)
	private := policyServer(t, true, func(c *config.Config) {
		c.AuthMode = "token"
		c.APIToken = strings.Repeat("x", 32)
	})
	policyCall(t, private, "GET", "/v1/meta", nil, 200, nil)
	policyCall(t, private, "GET", "/v1/meta?baseline=default", nil, 401, nil)
}

func TestDrainKeepsReadLeaseAndCleanupRoutes(t *testing.T) {
	s := policyServer(t, true, func(c *config.Config) { c.EnableLegacyCompile = true })
	var meta protocol.Metadata
	policyCall(t, s, "GET", "/v1/meta", nil, 200, &meta)
	req := sessionRequest()
	req.Workspace = "reuse"
	checkDecision(t, s, "POST", "/v1/sessions", req, 422, meta.Capabilities.Reuse.Checkpoint)
	var session protocol.Session
	policyCall(t, s, "POST", "/v1/sessions", sessionRequest(), 201, &session)
	deadline := time.Now().Add(20 * time.Second)
	s.jobs.BeginDrain(deadline)
	policyCall(t, s, "GET", "/v1/meta", nil, 200, &meta)
	c := meta.Capabilities
	if c.RealtimeSessions || c.QueuedJobs || c.CompileCache || c.ResourceArchiveUploads || !c.RemoteCleanup ||
		!c.ResourceEnvironments {
		t.Fatal("draining capabilities", c)
	}
	base := "/v1/sessions/" + session.ID
	checkDecision(t, s, "GET", "/readyz", nil, 503, *c.Admission)
	for _, route := range []string{"/v1/compile", "/v1/uploads/plans", "/v1/sessions", base + "/revisions", "/v1/uploads/a/commit",
		"/v1/environments/resolve", "/v1/environments/a/prepare"} {
		checkDecision(t, s, "POST", route, nil, 503, *c.Admission)
	}
	for _, route := range []string{"/v1/uploads/a/blobs/b", "/v1/environments/a/blobs/b", "/v1/environments/a/package-archives/b"} {
		checkDecision(t, s, "PUT", route, nil, 503, *c.Admission)
	}
	for _, route := range []string{base, "/healthz", "/v1/jobs", "/v1/environments", "/v1/projects/paper/cleanup?scope=cache"} {
		policyCall(t, s, "GET", route, nil, 200, nil)
	}
	policyCall(t, s, "POST", base+"/lease", nil, 200, &session)
	if !session.ExpiresAt.Equal(deadline) {
		t.Fatal("lease exceeded deadline")
	}
	policyCall(t, s, "DELETE", base, nil, 204, nil)
	var report protocol.CleanupReport
	route := "/v1/projects/paper/cleanup?scope=cache"
	policyCall(t, s, "GET", route, nil, 200, &report)
	policyCall(t, s, "DELETE", route+"&expectedDigest="+report.PlanDigest, nil, 200, nil)
}

func TestDrainServesResultsFromAcceptedWork(t *testing.T) {
	bin := t.TempDir()
	script := []byte("#!/bin/sh\ncat main.tex > main.pdf\n")
	if err := os.WriteFile(filepath.Join(bin, "latexmk"), script, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	s := policyServer(t, true, func(*config.Config) {})
	source := []byte("accepted job")
	hash := sha256.Sum256(source)
	digest := hex.EncodeToString(hash[:])
	manifest := protocol.UploadPlanRequest{
		ProjectID: "paper",
		Request:   sessionRequest().Request,
		Files: []protocol.ProjectFile{
			{Path: "main.tex", Size: int64(len(source)), SHA256: digest},
		},
	}
	var plan protocol.UploadPlan
	policyCall(t, s, "POST", "/v1/uploads/plans", manifest, 201, &plan)
	if err := s.projects.PutBlob("local", plan.UploadID, digest, bytes.NewReader(source)); err != nil {
		t.Fatal(err)
	}
	var job protocol.Job
	policyCall(t, s, "POST", "/v1/uploads/"+plan.UploadID+"/commit", nil, 202, &job)
	// Start workers after closing admission to make the pending state deterministic.
	s.jobs.BeginDrain(time.Now().Add(20 * time.Second))
	ctx, cancel := context.WithCancel(t.Context())
	s.jobs.Start(ctx)
	defer func() {
		cancel()
		if err := s.jobs.Wait(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	route := "/v1/jobs/" + job.ID
	deadline := time.Now().Add(10 * time.Second)
	for {
		var state protocol.Job
		policyCall(t, s, "GET", route, nil, 200, &state)
		if state.Status == "succeeded" {
			break
		}
		if (state.Status != "running" && state.Status != "queued") || time.Now().After(deadline) {
			t.Fatalf("accepted job did not finish: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	archive := policyCall(t, s, "GET", route+"/result", nil, 200, nil)
	if !bytes.HasPrefix(archive, []byte{0x1f, 0x8b}) {
		t.Fatal("result did not contain a gzip archive")
	}
}
