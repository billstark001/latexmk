package sandbox

import (
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/billstark001/latexmk/packages/server/internal/compile"
	"github.com/billstark001/latexmk/packages/server/internal/config"
	"github.com/billstark001/latexmk/packages/server/internal/resultarchive"
	"github.com/billstark001/latexmk/packages/shared/protocol"
)

func TestTransportRejectsSourceDescriptorMismatchBeforeStartingWorker(t *testing.T) {
	source := protocol.ProjectFile{Path: "main.tex", SHA256: strings.Repeat("a", 64), Size: 1}
	for _, descriptors := range []map[string]compile.File{
		nil,
		{"other.tex": {Size: 1, SHA256: source.SHA256}},
		{"main.tex": {Size: 2, SHA256: source.SHA256}},
		{"main.tex": {Size: 1, SHA256: strings.Repeat("b", 64)}},
	} {
		_, _, err := Run(
			context.Background(),
			config.Config{RunnerImage: "unused-image"},
			protocol.CompileRequest{},
			"attempt",
			[]protocol.ProjectFile{source},
			nil,
			"",
			descriptors,
			t.TempDir(),
			false,
			compile.ResourceInput{},
			nil,
		)
		if err == nil || !strings.Contains(err.Error(), "source descriptor") {
			t.Fatalf("descriptor mismatch was not rejected before worker startup: %v", err)
		}
	}
}

func TestRunnerCleanupAfterDockerExit(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mode           string
		compileSuccess bool
		wantError      bool
		wantCleanup    bool
	}{
		{name: "verified success", mode: "response", compileSuccess: true},
		{name: "verified compiler failure", mode: "response"},
		{name: "invalid successful response", mode: "invalid", wantError: true},
		{name: "process failure", mode: "failure", wantError: true, wantCleanup: true},
		{name: "cancelled process", mode: "cancel", wantError: true, wantCleanup: true},
		{name: "stream limit", mode: "overflow", wantError: true, wantCleanup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, transport := t.TempDir(), t.TempDir()
			output := compile.Output{Result: protocol.CompileResult{
				ProtocolVersion: protocol.Version, RequestID: "attempt",
				Entry: "main.tex", Engine: "xelatex", Success: tc.compileSuccess,
			}}
			if err := resultarchive.Write(filepath.Join(transport, "result.tar.gz"), output); err != nil {
				t.Fatal(err)
			}
			result, err := describeFile(transport, "result.tar.gz", 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			response := filepath.Join(transport, "response.tar.gz")
			if err := writeArchiveFile(
				response,
				[]archiveMember{{name: "result.tar.gz", file: result}},
				1<<20,
				gzip.NoCompression,
			); err != nil {
				t.Fatal(err)
			}
			if tc.mode == "invalid" {
				if err := os.WriteFile(response, []byte("invalid gzip"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.mode == "overflow" {
				if err := os.WriteFile(response, make([]byte, 3<<20), 0600); err != nil {
					t.Fatal(err)
				}
			}
			commands, ready := filepath.Join(transport, "commands"), filepath.Join(transport, "ready")
			script := `#!/bin/sh
set -eu
printf '%s\n' "$1" >> "$FAKE_DOCKER_COMMANDS"
if test "$1" = rm; then exit 0; fi
cat > /dev/null
case "$FAKE_DOCKER_MODE" in
  failure) exit 125 ;;
  cancel) touch "$FAKE_DOCKER_READY"; sleep 30; exit 1 ;;
esac
cat "$FAKE_DOCKER_RESPONSE"
`
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("FAKE_DOCKER_COMMANDS", commands)
			t.Setenv("FAKE_DOCKER_READY", ready)
			t.Setenv("FAKE_DOCKER_MODE", tc.mode)
			t.Setenv("FAKE_DOCKER_RESPONSE", response)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cancelled := make(chan error, 1)
			if tc.mode == "cancel" {
				go func() {
					ticker := time.NewTicker(time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							cancelled <- ctx.Err()
							return
						case <-ticker.C:
							if _, err := os.Stat(ready); err == nil {
								cancel()
								cancelled <- nil
								return
							}
						}
					}
				}()
			}
			var observed []AttemptTimings
			got, _, err := Run(
				ctx, config.Config{
					RunnerImage: "fake-image", RunnerWorkspaceBytes: 1 << 20,
					MaxFiles: 10, MaxArtifactBytes: 1 << 20, MaxLogBytes: 4096,
				},
				protocol.CompileRequest{Entry: "main.tex", Engine: "xelatex"}, "attempt",
				nil, nil, "", nil, t.TempDir(), false, compile.ResourceInput{},
				func(timing AttemptTimings) { observed = append(observed, timing) },
			)
			if (err != nil) != tc.wantError {
				t.Fatalf("error = %v, want error %t", err, tc.wantError)
			}
			if tc.mode == "cancel" {
				if cause := <-cancelled; cause != nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation = %v, run error = %v", cause, err)
				}
			}
			if err == nil && got.Result.Success != tc.compileSuccess {
				t.Fatalf("compiler success = %t, want %t", got.Result.Success, tc.compileSuccess)
			}
			calls, readErr := os.ReadFile(commands)
			if readErr != nil {
				t.Fatal(readErr)
			}
			wantCalls := "run\n"
			if tc.wantCleanup {
				wantCalls += "rm\n"
			}
			if string(calls) != wantCalls {
				t.Fatalf("docker calls = %q, want %q", calls, wantCalls)
			}
			if len(observed) != 1 {
				t.Fatalf("timing records = %d, want one", len(observed))
			}
			timing := observed[0]
			if timing.AttemptID != "attempt" || timing.CleanupAttempted != tc.wantCleanup ||
				timing.DockerSucceeded == tc.wantCleanup || timing.DockerRunNS <= 0 || timing.TotalNS < timing.DockerRunNS {
				t.Fatalf("invalid timing record: %+v", timing)
			}
		})
	}
}
