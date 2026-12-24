package client

import (
	"errors"
	"strings"
	"testing"

	"github.com/billstark001/latexmk/packages/shared/protocol"
	"github.com/billstark001/latexmk/packages/shared/resources"
)

func TestRealtimePolicyUsesSelectedBaseline(t *testing.T) {
	for _, test := range []struct {
		name            string
		globalIsolation bool
		baseline        *resources.Baseline
		wantError       bool
	}{
		{"selected-image", false, &resources.Baseline{ID: "image", Image: "runner@sha256:" + strings.Repeat("a", 64)}, false},
		{"selected-native", true, &resources.Baseline{ID: "native"}, true},
		{"legacy-image", true, nil, false},
		{"legacy-native", false, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := &Client{}
			if test.baseline != nil {
				c.SetBaseline(*test.baseline)
			}
			meta := protocol.Metadata{Capabilities: protocol.Capabilities{
				RealtimeSessions: true, CompileCache: true, IsolatedWorkspaces: test.globalIsolation,
			}}
			req := protocol.CompileRequest{Auxiliary: protocol.AuxiliaryOptions{Server: "reuse"}}
			err := c.ValidateRealtimeRequest(req, "reuse", meta)
			if (err != nil) != test.wantError {
				t.Fatalf("ValidateRealtimeRequest() = %v; wantError %t", err, test.wantError)
			}
		})
	}
}

func TestRealtimePolicyRejectsUnavailableCacheAndImageShellEscape(t *testing.T) {
	c := &Client{}
	c.SetBaseline(resources.Baseline{Image: "runner@sha256:" + strings.Repeat("a", 64)})
	meta := protocol.Metadata{Capabilities: protocol.Capabilities{AuxiliaryRetention: true, RealtimeSessions: true}}
	req := protocol.CompileRequest{Auxiliary: protocol.AuxiliaryOptions{Server: "reuse"}}
	if err := c.ValidateRealtimeRequest(
		req,
		"reuse",
		meta,
	); err == nil ||
		!strings.Contains(err.Error(), "compile cache") {
		t.Fatalf("missing cache: %v", err)
	}
	meta.Capabilities.CompileCache = true
	req.ShellEscape = true
	if err := c.ValidateRealtimeRequest(
		req,
		"reuse",
		meta,
	); err == nil ||
		!strings.Contains(err.Error(), "shell escape") {
		t.Fatalf("image shell escape: %v", err)
	}
	// Fresh isolated sessions have the same shell policy as reusable ones.
	req.Auxiliary.Server = "none"
	if err := c.ValidateRealtimeRequest(
		req,
		"fresh",
		meta,
	); err == nil ||
		!strings.Contains(err.Error(), "shell escape") {
		t.Fatalf("fresh image shell escape: %v", err)
	}
}

func TestPortableAndCheckpointReuseAreDistinct(t *testing.T) {
	on := protocol.Availability{State: "enabled"}
	off := protocol.Availability{State: "disabled", Code: "compile_cache_disabled", Message: "cache disabled"}
	for _, isolated := range []bool{false, true} {
		c := &Client{}
		meta := protocol.Metadata{Capabilities: protocol.Capabilities{
			RealtimeSessions: true, CompileCache: true, QueuedJobs: true, IncrementalUpload: true,
			IsolatedWorkspaces: isolated, AuxiliaryRetention: true,
			Reuse: &protocol.ReuseCapabilities{Realtime: on, Portable: on, Checkpoint: on},
		}}
		if !isolated {
			meta.Capabilities.Reuse.Checkpoint = protocol.Availability{State: "unsupported",
				Code: "checkpoint_unsupported", Message: "isolated baseline required"}
		}
		req := protocol.CompileRequest{Auxiliary: protocol.AuxiliaryOptions{Server: "reuse"}}
		if err := c.ValidateRealtimeRequest(req, "fresh", meta); err != nil {
			t.Fatalf("portable fresh workspace on isolated=%t: %v", isolated, err)
		}
		if err := ValidateCompileRequest(req, meta); err != nil {
			t.Fatalf("ordinary portable compilation on isolated=%t: %v", isolated, err)
		}
		if err := c.ValidateRealtimeRequest(req, "reuse", meta); (err == nil) != isolated {
			t.Fatalf("checkpoint on isolated=%t: %v", isolated, err)
		}
		meta.Capabilities.Reuse.Portable = off
		meta.Capabilities.CompileCache = false
		if err := c.ValidateRealtimeRequest(req, "fresh", meta); err == nil {
			t.Fatal("portable realtime reuse ignored disabled cache")
		}
		if err := ValidateCompileRequest(req, meta); err == nil {
			t.Fatal("ordinary auxiliary reuse ignored disabled cache")
		}
		req.Auxiliary.Server = "retain"
		if err := c.ValidateRealtimeRequest(req, "fresh", meta); err != nil {
			t.Fatalf("portable cache disabled independent retention: %v", err)
		}
		if err := c.ValidateRealtimeRequest(req, "reuse", meta); err == nil {
			t.Fatal("checkpoint accepted without auxiliary.server reuse")
		}
	}
}

func TestExplicitPortableRealtimeReuseRequiresAdvertisedSupport(t *testing.T) {
	meta := protocol.Metadata{Capabilities: protocol.Capabilities{
		RealtimeSessions: true, CompileCache: true, IsolatedWorkspaces: true,
	}}
	req := protocol.CompileRequest{Auxiliary: protocol.AuxiliaryOptions{Server: "reuse"}}
	if err := (&Client{}).ValidateRealtimeRequest(req, "fresh", meta); err == nil {
		t.Fatal("server without fresh reuse discovery may silently ignore requested state")
	}
}

func TestRuntimePreflightForOrdinaryAndRealtimeRequests(t *testing.T) {
	for _, tc := range []struct {
		engine                string
		isolated, shellEscape bool
		code                  string
	}{
		{"xelatex", false, false, ""},
		{"lualatex", false, false, "engine_disabled"},
		{"xelatex", true, true, "shell_escape_unsupported"},
		{"xelatex", false, true, "shell_escape_disabled"},
	} {
		meta := protocol.Metadata{Capabilities: protocol.Capabilities{
			Baseline: "selected", Engines: []string{"xelatex"}, RealtimeSessions: true, IsolatedWorkspaces: tc.isolated,
		}}
		c := &Client{}
		req := protocol.CompileRequest{Engine: tc.engine, ShellEscape: tc.shellEscape}
		for _, err := range []error{ValidateCompileRequest(req, meta), c.ValidateRealtimeRequest(req, "fresh", meta)} {
			if tc.code == "" && err == nil {
				continue
			}
			var policy *protocol.Availability
			if !errors.As(err, &policy) || policy.Code != tc.code || policy.Retryable {
				t.Fatalf("want %q, got %v", tc.code, err)
			}
		}
	}
}
