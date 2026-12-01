package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/billstark001/latexmk/packages/cli/internal/client"
	"github.com/billstark001/latexmk/packages/shared/protocol"
)

func TestRealtimeRefreshesConflictAndReplaysAmbiguousCommit(t *testing.T) {
	root := t.TempDir()
	entry := filepath.Join(root, "main.tex")
	if err := os.WriteFile(entry, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	observation := liveObservation{changed: make(chan struct{}, 1), reload: make(chan struct{}, 1)}
	ambiguous := make(chan struct{})
	var plans []protocol.UploadPlanRequest
	var commits []protocol.RevisionRequest
	var mu sync.Mutex
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/uploads/plans":
			mu.Lock()
			defer mu.Unlock()
			var plan protocol.UploadPlanRequest
			if err := json.NewDecoder(r.Body).Decode(&plan); err != nil {
				t.Error(err)
			}
			plans = append(plans, plan)
			_ = json.NewEncoder(w).Encode(protocol.UploadPlan{UploadID: fmt.Sprintf("upl_%d", len(plans))})
		case "/v1/sessions/ses_test":
			if reads.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(protocol.Session{ID: "ses_test", Revision: 1})
				return
			}
			// Resync learns another writer's revision before replaying our receipt.
			_ = json.NewEncoder(w).Encode(protocol.Session{ID: "ses_test", Revision: 3, LatestJobID: "job_3"})
			observation.changed <- struct{}{}
		case "/v1/sessions/ses_test/revisions":
			mu.Lock()
			defer mu.Unlock()
			var commit protocol.RevisionRequest
			if err := json.NewDecoder(r.Body).Decode(&commit); err != nil {
				t.Error(err)
			}
			commits = append(commits, commit)
			switch len(commits) {
			case 1:
				if err := os.WriteFile(entry, []byte("two"), 0600); err != nil {
					t.Error(err)
				}
				http.Error(w, "stale revision", http.StatusConflict)
			case 2:
				close(ambiguous)
				http.Error(w, "admission response lost", http.StatusServiceUnavailable)
			case 3:
				if err := os.WriteFile(entry, []byte("three"), 0600); err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(protocol.Job{ID: "job_2", SessionID: "ses_test", Revision: 2})
			case 4:
				_ = json.NewEncoder(w).Encode(protocol.Job{ID: "job_4", SessionID: "ses_test", Revision: 4})
				observation.reload <- struct{}{}
			default:
				t.Error("unexpected duplicate admission")
				http.Error(w, "duplicate", http.StatusBadRequest)
			}
		case "/v1/sessions/ses_test/events":
			select {
			case <-r.Context().Done():
				return
			case <-ambiguous:
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"sequence\":1,\"type\":\"resync\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/v1/jobs/job_3":
			_ = json.NewEncoder(
				w,
			).Encode(
				protocol.Job{ID: "job_3", SessionID: "ses_test", Revision: 3, Status: "running"},
			)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL, "", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	c.ProjectRoot, c.ProjectID, c.UploadMode = root, "paper", "all"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, _, stderr := captureCommandOutput(t, func() int {
		return runLiveSession(ctx, c, protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
			compileOptions{timeout: time.Second}, protocol.Metadata{}, protocol.Session{ID: "ses_test"}, observation)
	})
	mu.Lock()
	defer mu.Unlock()
	if code != reloadLiveSettings || reads.Load() != 2 || len(plans) != 3 || len(commits) != 4 {
		t.Fatalf("conflict recovery failed: code=%d reads=%d plans=%d commits=%d log=%s",
			code, reads.Load(), len(plans), len(commits), stderr)
	}
	if commits[0].BaseRevision != 0 || commits[1].BaseRevision != 1 || commits[1] != commits[2] ||
		commits[3].BaseRevision != 3 || commits[0].IdempotencyKey == commits[1].IdempotencyKey ||
		commits[0].UploadID == commits[1].UploadID {
		t.Fatalf("rejected payload or ambiguous replay changed incorrectly: %+v", commits)
	}
	digest := sha256.Sum256([]byte("two"))
	if len(plans[1].Files) != 1 || plans[1].Files[0].SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("conflict retry did not capture the current sources: %+v", plans[1])
	}
}

func TestRealtimeCompletionFallsBackWhenEventAndJobDisagree(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.tex"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	observation := liveObservation{reload: make(chan struct{}, 1)}
	committed := make(chan struct{})
	var stateReads, jobReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/uploads/plans":
			_ = json.NewEncoder(w).Encode(protocol.UploadPlan{UploadID: "upl_test"})
		case "/v1/sessions/ses_test/revisions":
			_ = json.NewEncoder(w).Encode(protocol.Job{ID: "job_1", SessionID: "ses_test", Revision: 1})
			close(committed)
		case "/v1/jobs/job_1":
			jobReads.Add(1)
			// The event claims success, while the immutable job records failure.
			_ = json.NewEncoder(w).Encode(protocol.Job{
				ID: "job_1", SessionID: "ses_test", Revision: 1, Status: "failed", Error: "actual failure",
			})
			if stateReads.Load() > 0 {
				observation.reload <- struct{}{}
			}
		case "/v1/sessions/ses_test":
			stateReads.Add(1)
			_ = json.NewEncoder(w).Encode(protocol.Session{ID: "ses_test", Revision: 1, LatestJobID: "job_1"})
		case "/v1/sessions/ses_test/events":
			select {
			case <-r.Context().Done():
				return
			case <-committed:
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(
				w,
				"data: {\"sequence\":1,\"type\":\"finished\",\"jobId\":\"job_1\",\"revision\":1,\"status\":\"succeeded\"}\n\n",
			)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL, "", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	c.ProjectRoot, c.ProjectID, c.UploadMode = root, "paper", "all"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	code, _, stderr := captureCommandOutput(t, func() int {
		return runLiveSession(ctx, c, protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
			compileOptions{timeout: time.Second}, protocol.Metadata{}, protocol.Session{ID: "ses_test"}, observation)
	})
	if code != reloadLiveSettings || stateReads.Load() != 1 || jobReads.Load() != 2 ||
		!strings.Contains(stderr, "actual failure") {
		t.Fatalf("unusable completion did not refresh state: code=%d states=%d jobs=%d log=%s",
			code, stateReads.Load(), jobReads.Load(), stderr)
	}
}

func TestRealtimeExpiredCompletionRefreshesToNewerSuccess(t *testing.T) {
	for _, expired := range []string{"job", "result"} {
		t.Run(expired, func(t *testing.T) {
			root := t.TempDir()
			output := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "main.tex"), []byte("source"), 0600); err != nil {
				t.Fatal(err)
			}
			pdf := "newest verified PDF"
			digest := sha256.Sum256([]byte(pdf))
			result := protocol.CompileResult{
				ProtocolVersion: protocol.Version, RequestID: "job_2", SessionID: "ses_test", Revision: 2,
				Entry: "main.tex", Engine: "xelatex", Success: true,
				Artifacts: []protocol.Artifact{
					{Path: "main.pdf", Size: int64(len(pdf)), SHA256: hex.EncodeToString(digest[:])},
				},
			}
			newJob := protocol.Job{
				ID:        "job_2",
				SessionID: "ses_test",
				Revision:  2,
				Status:    "succeeded",
				Result:    &result,
			}
			archive := packArchive(t, result, map[string]string{"main.pdf": pdf})
			committed := make(chan struct{})
			var states, oldReads, newReads, downloads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/uploads/plans":
					_ = json.NewEncoder(w).Encode(protocol.UploadPlan{UploadID: "upl_test"})
				case "/v1/sessions/ses_test/revisions":
					_ = json.NewEncoder(w).Encode(newJob)
					close(committed)
				case "/v1/sessions/ses_test":
					states.Add(1)
					_ = json.NewEncoder(w).Encode(protocol.Session{
						ID: "ses_test", Revision: 2, LatestJobID: "job_2", LastSuccessfulJobID: "job_2",
					})
				case "/v1/jobs/job_1":
					oldReads.Add(1)
					if expired == "job" {
						http.NotFound(w, r)
						return
					}
					oldResult := result
					oldResult.RequestID, oldResult.Revision = "job_1", 1
					_ = json.NewEncoder(w).Encode(protocol.Job{
						ID: "job_1", SessionID: "ses_test", Revision: 1, Status: "succeeded", Result: &oldResult,
					})
				case "/v1/jobs/job_2":
					newReads.Add(1)
					_ = json.NewEncoder(w).Encode(newJob)
				case "/v1/jobs/job_2/result":
					downloads.Add(1)
					_, _ = w.Write(archive)
				case "/v1/sessions/ses_test/events":
					select {
					case <-r.Context().Done():
						return
					case <-committed:
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprint(
						w,
						"data: {\"sequence\":1,\"type\":\"finished\",\"jobId\":\"job_1\",\"revision\":1,\"status\":\"succeeded\"}\n\n",
					)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			c, err := client.New(server.URL, "", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			c.ProjectRoot, c.ProjectID, c.UploadMode = root, "paper", "all"
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			published := make(chan struct{})
			go func() {
				defer close(published)
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						pointers, _ := filepath.Glob(filepath.Join(output, ".latexmk-live", "*", "current.json"))
						if len(pointers) > 0 {
							cancel()
							return
						}
					}
				}
			}()
			code, _, stderr := captureCommandOutput(t, func() int {
				return runLiveSession(ctx, c, protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
					compileOptions{timeout: time.Second, outDir: output}, protocol.Metadata{},
					protocol.Session{ID: "ses_test", Revision: 1}, liveObservation{})
			})
			<-published
			if code != 0 || states.Load() != 1 || oldReads.Load() != 1 || newReads.Load() != 1 ||
				downloads.Load() != 1 {
				t.Fatalf("expired %s lost newer success: code=%d states=%d old=%d new=%d downloads=%d log=%s",
					expired, code, states.Load(), oldReads.Load(), newReads.Load(), downloads.Load(), stderr)
			}
			pointers, _ := filepath.Glob(filepath.Join(output, ".latexmk-live", "*", "current.json"))
			if len(pointers) != 1 {
				t.Fatalf("newer success was not published: %s", stderr)
			}
			raw, err := os.ReadFile(pointers[0])
			var publication client.LivePublication
			if err != nil || json.Unmarshal(raw, &publication) != nil || publication.JobID != "job_2" {
				t.Fatalf("wrong preview after expired completion: %s %v", raw, err)
			}
		})
	}
}

func TestSessionObservationCoalescesCompletionsIntoResync(t *testing.T) {
	reconnected := make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > 1 {
			close(reconnected)
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for index, status := range []string{"succeeded", "failed"} {
			_, _ = fmt.Fprintf(
				w,
				"data: {\"sequence\":%d,\"type\":\"finished\",\"jobId\":\"job_%s\",\"revision\":1,\"status\":%q}\n\n",
				index+1,
				status,
				status,
			)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL, "", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	events := observeSession(ctx, c, "ses_test", nil)
	// Reconnection starts after the first response and both callbacks finish.
	select {
	case <-reconnected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if event := <-events; event.Type != "resync" || event.Sequence != 2 {
		t.Fatalf("coalesced success/failure did not force state reconciliation: %+v", event)
	}
}

func TestRealtimeRetriesTransientDiagnosticDownload(t *testing.T) {
	t.Setenv("LATEXMK_REALTIME_DIAGNOSTICS", "1")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.tex"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	result := protocol.CompileResult{
		ProtocolVersion: protocol.Version,
		RequestID:       "job_failed",
		SessionID:       "ses_test",
		Revision:        1,
		Entry:           "main.tex",
		Engine:          "xelatex",
		Error:           "diagnostic recovered",
	}
	job := protocol.Job{
		ID:        result.RequestID,
		SessionID: result.SessionID,
		Revision:  1,
		Status:    "failed",
		Result:    &result,
	}
	session := protocol.Session{ID: result.SessionID, Revision: 1, LatestJobID: job.ID}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(
		&tar.Header{Name: "result.json", Mode: 0600, Size: int64(len(raw)), Typeflag: tar.TypeReg},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(raw); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stdout.log", "stderr.log"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	var downloads atomic.Int32
	var jobReads atomic.Int32
	var recoveredReports atomic.Int32
	var submitted atomic.Bool
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/uploads/plans":
			_ = json.NewEncoder(w).Encode(protocol.UploadPlan{UploadID: "upl_test"})
		case "/v1/sessions/ses_test":
			// After recovery, allow another report to finish before stopping on
			// the next event. This verifies deduplication without a short timer.
			if downloads.Load() >= 2 && recoveredReports.Add(1) == 2 {
				cancel()
			}
			_ = json.NewEncoder(w).Encode(session)
		case "/v1/sessions/ses_test/revisions":
			submitted.Store(true)
			_ = json.NewEncoder(w).Encode(job)
		case "/v1/jobs/job_failed":
			jobReads.Add(1)
			_ = json.NewEncoder(w).Encode(job)
		case "/v1/jobs/job_failed/result":
			if downloads.Add(1) == 1 {
				http.Error(w, "temporary failure", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write(archive.Bytes())
		case "/v1/sessions/ses_test/events":
			w.Header().Set("Content-Type", "text/event-stream")
			ticker := time.NewTicker(20 * time.Millisecond)
			defer ticker.Stop()
			for sequence := 1; ; sequence++ {
				select {
				case <-r.Context().Done():
					return
				case <-ticker.C:
					if !submitted.Load() {
						continue
					}
					_, _ = fmt.Fprintf(
						w,
						"event: session\nid: %d\ndata: {\"sequence\":%d,\"type\":\"finished\",\"status\":\"failed\"}\n\n",
						sequence,
						sequence,
					)
					w.(http.Flusher).Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL, "", 10*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	c.ProjectRoot, c.ProjectID, c.UploadMode = root, "paper", "all"
	_, _, stderr := captureCommandOutput(t, func() int {
		return runLiveSession(
			ctx,
			c,
			protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
			compileOptions{timeout: 10 * time.Second, outDir: t.TempDir()},
			protocol.Metadata{Capabilities: protocol.Capabilities{MaxFiles: 10, MaxExpandedBytes: 1024}},
			session,
			liveObservation{timing: newLiveTiming()},
		)
	})
	if downloads.Load() != 2 || !strings.Contains(stderr, result.Error) {
		t.Fatalf("diagnostics were not recovered exactly once: downloads=%d, stderr=%s", downloads.Load(), stderr)
	}
	if jobReads.Load() != 2 {
		t.Fatalf("already processed failure was fetched again: reads=%d", jobReads.Load())
	}
	if recoveredReports.Load() < 2 {
		t.Fatal("session stopped before checking later events for duplicate diagnostics")
	}
	var downloadEvents []liveTimingEvent
	for _, event := range readLiveTiming(t, stderr) {
		if event.Event == "download_diagnostic" {
			downloadEvents = append(downloadEvents, event)
		}
	}
	if len(downloadEvents) != 2 || downloadEvents[0].OK || !downloadEvents[1].OK {
		t.Fatalf("download retry timing was not recorded: %+v", downloadEvents)
	}
	for _, event := range downloadEvents {
		if event.SessionID != session.ID || event.JobID != job.ID || event.Revision != 1 || event.DurationNS == nil ||
			*event.DurationNS < 0 {
			t.Fatalf("failed/successful download lost its correlation or timing: %+v", event)
		}
	}
}

func TestRealtimeSettingsChangeCancelsInFlightOperations(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, ".latexmk.json")
	if err := os.WriteFile(cfg, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.tex"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := client.New("http://127.0.0.1:8080", "", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	c.ProjectRoot, c.UploadMode = root, "all"
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	observation := observeLive(
		ctx,
		c,
		protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
		compileOptions{
			projectRoot:   root,
			watchInterval: 20 * time.Millisecond,
			watchDebounce: 10 * time.Millisecond,
			watchMaxWait:  time.Second,
			controlFiles:  []string{cfg},
		},
		cancel,
		nil,
	)
	if err := os.WriteFile(cfg, []byte("{\"outDir\":\"changed\"}"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		if !errors.Is(context.Cause(ctx), errLiveSettingsChanged) {
			t.Fatal(context.Cause(ctx))
		}
	case err := <-observation.errors:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("settings change left upload context active")
	}
}

func TestCompilerReportDoesNotExecuteTerminalControls(t *testing.T) {
	_, stdout, stderr := captureCommandOutput(t, func() int {
		return reportCompile(
			client.CompileOutput{
				Result: protocol.CompileResult{Success: true},
				Stdout: []byte("中文\n\x1b]52;clipboard\a\r\u009bunsafe"),
				Stderr: []byte("\x1b[2Jerror"),
			},
			nil,
			compileOptions{},
		)
	})
	if strings.ContainsAny(stdout+stderr, "\x1b\a\r\u009b") || !strings.Contains(stdout, "中文\n") {
		t.Fatalf("unsafe terminal text: %q %q", stdout, stderr)
	}
}

func TestRealtimeUploadPolicyChangesCancelInFlightOperations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		manifest string
		git      bool
	}{
		{name: ".latexmkignore"},
		{name: ".latexmk-manifest", manifest: ".latexmk-manifest"},
		{name: ".gitignore", git: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.git {
				command := exec.Command("git", "init", "--quiet")
				command.Dir = root
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("initialize Git policy fixture: %v: %s", err, output)
				}
			}
			policy := filepath.Join(root, tc.name)
			if err := os.WriteFile(policy, []byte("\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "main.tex"), []byte("source"), 0600); err != nil {
				t.Fatal(err)
			}
			c, err := client.New("http://127.0.0.1:8080", "", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			c.ProjectRoot, c.UploadMode, c.RespectGitIgnore = root, "all", tc.git
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			observation := observeLive(ctx, c, protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
				compileOptions{
					projectRoot:   root,
					manifestFile:  tc.manifest,
					gitIgnore:     tc.git,
					watchInterval: 20 * time.Millisecond,
					watchDebounce: 10 * time.Millisecond,
					watchMaxWait:  time.Second,
				}, cancel, nil)
			if err := os.WriteFile(policy, []byte("# changed policy\n"), 0600); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				if !errors.Is(context.Cause(ctx), errLiveSettingsChanged) {
					t.Fatal(context.Cause(ctx))
				}
			case err := <-observation.errors:
				t.Fatal(err)
			case <-time.After(3 * time.Second):
				t.Fatal("upload-policy change left the current operation active")
			}
		})
	}
}

func TestRealtimeShortLeaseRenewsDuringBlockedUploadWithoutEvents(t *testing.T) {
	var renewals atomic.Int64
	var renewed atomic.Int64
	renewed.Store(time.Now().UnixNano())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/uploads/plans" {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
			return
		}
		if r.URL.Path != "/v1/sessions/ses_short" && r.URL.Path != "/v1/sessions/ses_short/lease" {
			http.Error(w, "event streaming unavailable", http.StatusServiceUnavailable)
			return
		}
		if time.Since(time.Unix(0, renewed.Load())) >= 450*time.Millisecond {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/sessions/ses_short/lease" {
			if r.Method != http.MethodPost {
				t.Error("lease renewal must be explicit POST")
			}
			renewed.Store(time.Now().UnixNano())
			renewals.Add(1)
		}
		_ = json.NewEncoder(w).Encode(protocol.Session{ID: "ses_short"})
	}))
	defer server.Close()
	c, err := client.New(server.URL, "", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	c.ProjectRoot, c.UploadMode = t.TempDir(), "all"
	if err := os.WriteFile(filepath.Join(c.ProjectRoot, "main.tex"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 850*time.Millisecond)
	defer cancel()
	var code int
	_, _, _ = captureCommandOutput(t, func() int {
		code = runLiveSession(ctx, c, protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"},
			compileOptions{timeout: time.Second},
			protocol.Metadata{Capabilities: protocol.Capabilities{SessionTTLMS: 450}},
			protocol.Session{ID: "ses_short"}, liveObservation{})
		return code
	})
	if code != 0 || renewals.Load() < 3 {
		t.Fatalf("short lease expired during upload: code=%d, renewals=%d", code, renewals.Load())
	}
}
