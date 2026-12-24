package config

import (
	"testing"

	"github.com/billstark001/latexmk/packages/shared/protocol"
)

func TestPolicyDefaultsAndIndependentLimits(t *testing.T) {
	t.Setenv("LATEXMK_AUTH_MODE", "none")
	t.Setenv("LATEXMK_RUNTIME_INVENTORY_DIR", t.TempDir())
	for _, key := range []string{"RESOURCE_MODE", "RESOURCE_ARCHIVE_UPLOADS", "RESOURCE_ARCHIVE_DOWNLOADS", "REQUIRE_PINNED_INDEX"} {
		t.Setenv("LATEXMK_"+key, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Resources(); got != (protocol.ResourcePolicy{Mode: "prepare", ArchiveUploads: true, ArchiveDownloads: true}) {
		t.Fatal(got)
	}
	t.Setenv("LATEXMK_RESOURCE_ARCHIVE_DOWNLOADS", "false")
	t.Setenv("LATEXMK_REQUIRE_PINNED_INDEX", "true")
	t.Setenv("LATEXMK_MAX_REALTIME_SESSIONS", "0")
	t.Setenv("LATEXMK_MAX_COMPILE_CACHE_BYTES", "0")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.ResourceAccess(true)
	if a.ArchiveDownloads.State != "disabled" || a.ArchiveUploads.State != "enabled" ||
		a.PackageIndex.Code != "resource_index_required" || a.Preparation.Err() != nil ||
		cfg.Reuse().Realtime.State != "disabled" || cfg.Reuse().Portable.State != "disabled" {
		t.Fatalf("unexpected capabilities %+v %+v", a, cfg.Reuse())
	}
	for key, value := range map[string]string{
		"RESOURCE_MODE": "read-only", "RESOURCE_ARCHIVE_UPLOADS": "sometimes", "RESOURCE_ARCHIVE_DOWNLOADS": "maybe",
		"REQUIRE_PINNED_INDEX": "required", "MAX_RESOURCE_BYTES": "0", "MAX_RESOURCE_FILES": "0",
		"RESOURCE_CACHE_BYTES": "0", "MAX_CONCURRENT_RESOURCE_PREPARES": "0", "COMPILE_CACHE_RETENTION": "0",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv("LATEXMK_"+key, value)
			if _, err := Load(); err == nil {
				t.Fatalf("accepted %s=%s", key, value)
			}
		})
	}
}
