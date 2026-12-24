package config

import (
	"errors"
	"strings"

	"github.com/billstark001/latexmk/packages/shared/protocol"
)

func (c *Config) loadResourcePolicy() error {
	p := &c.ResourcePolicy
	p.Mode = strings.TrimSpace(env("LATEXMK_RESOURCE_MODE", "prepare"))
	switch p.Mode {
	case "prepare", "existing", "disabled":
	default:
		return errors.New("LATEXMK_RESOURCE_MODE must be prepare, existing or disabled")
	}
	var err error
	if p.ArchiveUploads, err = envBool("LATEXMK_RESOURCE_ARCHIVE_UPLOADS", true); err != nil {
		return err
	}
	if p.ArchiveDownloads, err = envBool("LATEXMK_RESOURCE_ARCHIVE_DOWNLOADS", true); err != nil {
		return err
	}
	p.RequirePinnedIndex, err = envBool("LATEXMK_REQUIRE_PINNED_INDEX", false)
	return err
}

// Resources supplies the same defaults for programmatically constructed servers.
func (c Config) Resources() protocol.ResourcePolicy {
	if c.ResourcePolicy.Mode == "" {
		return protocol.ResourcePolicy{Mode: "prepare", ArchiveUploads: true, ArchiveDownloads: true}
	}
	return c.ResourcePolicy
}

func disabled(code, message string) protocol.Availability {
	return protocol.Availability{State: "disabled", Code: code, Message: message}
}

func (c Config) ResourceAccess(available bool) protocol.ResourceAccess {
	p := c.Resources()
	use := protocol.Availability{State: "enabled"}
	switch {
	case p.Mode == "disabled":
		use = disabled("resource_environments_disabled", "resource environments are disabled")
	case !available:
		use = protocol.Availability{State: "unavailable", Code: "resource_environments_unavailable",
			Message: "resource environments are unavailable", Retryable: true}
	}
	prepare := use
	if use.State == "enabled" && p.Mode == "existing" {
		prepare = disabled("resource_preparation_disabled", "only existing ready environments may be used")
	}
	a := protocol.ResourceAccess{Policy: p, Environments: use, Preparation: prepare,
		ArchiveUploads: prepare, ArchiveDownloads: prepare, PackageIndex: prepare}
	if prepare.State != "enabled" {
		return a
	}
	if !p.ArchiveUploads {
		a.ArchiveUploads = disabled("resource_archive_uploads_disabled", "client package archive uploads are disabled")
	}
	if !p.ArchiveDownloads {
		a.ArchiveDownloads = disabled(
			"resource_archive_downloads_disabled",
			"server package archive downloads are disabled",
		)
	}
	if p.RequirePinnedIndex && c.ResourcePackageIndex == nil {
		a.PackageIndex = protocol.Availability{State: "unavailable", Code: "resource_index_required",
			Message: "this deployment requires a pinned package index"}
	}
	return a
}

// Reuse evaluates the selected runner with the controller's shared limits.
func (c Config) Reuse() protocol.ReuseCapabilities {
	on := protocol.Availability{State: "enabled"}
	r := protocol.ReuseCapabilities{Realtime: on, Portable: on, Checkpoint: on}
	if c.MaxRealtimeSessions <= 0 {
		r.Realtime = disabled("realtime_disabled", "realtime sessions are disabled")
	}
	if c.CompileCacheRetention <= 0 || c.MaxCompileCacheBytes <= 0 {
		r.Portable = disabled("compile_cache_disabled", "server compile cache is not enabled for this request")
	}
	switch {
	case r.Realtime.State != "enabled":
		r.Checkpoint = r.Realtime
	case r.Portable.State != "enabled":
		r.Checkpoint = r.Portable
	case c.RunnerImage == "":
		r.Checkpoint = protocol.Availability{State: "unsupported", Code: "checkpoint_unsupported",
			Message: "workspace reuse requires an isolated runner"}
	}
	return r
}
