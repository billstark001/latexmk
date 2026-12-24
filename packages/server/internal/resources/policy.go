package resources

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/billstark001/latexmk/packages/shared/protocol"
	model "github.com/billstark001/latexmk/packages/shared/resources"
)

// ResourceAccess reports prerequisites for resolving additional packages.
// Installed packages and prepared environments do not require an index.
// Check the controller's local descriptor here, leaving content verification
// and bounded parsing to the resolver. Discovery never probes a remote source.
func (m *Manager) ResourceAccess(baseline model.Baseline) protocol.ResourceAccess {
	access := m.cfg.ResourceAccess(true)
	if access.PackageIndex.Err() != nil {
		return access
	}
	index := m.cfg.ResourcePackageIndex
	switch {
	case baseline.Image != m.cfg.RunnerImage:
		access.PackageIndex = protocol.Availability{
			State: "unsupported", Code: "resource_package_unsupported",
			Message: "alternate runners may only use their installed TeX Live packages",
		}
	case validatePackageRepository(baseline) != nil:
		access.PackageIndex = protocol.Availability{
			State: "unavailable", Code: "resource_runtime_unavailable",
			Message: "the baseline has no usable TeX Live snapshot",
		}
	case index != nil:
		if index.Validate() != nil || index.Repository != baseline.Repository ||
			index.TexliveYear != baseline.TexliveYear {
			access.PackageIndex = protocol.Availability{
				State: "unavailable", Code: "resource_index_invalid",
				Message: "the pinned package index does not match this baseline",
			}
			return access
		}
		info, err := os.Lstat(index.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxPackageMetadataBytes {
			access.PackageIndex = protocol.Availability{
				State: "unavailable", Code: "resource_index_unavailable",
				Message: "the pinned package index is unavailable",
			}
		}
	}
	return access
}

// resolveExisting finds the owner's original, already-resolved package closure
// without parsing an index, importing catalog files or changing any grant.
// Match the whole spec, including export permissions omitted from compiler
// identity. A lock disambiguates multiple revisions of the same package set.
func (m *Manager) resolveExisting(
	ctx context.Context, owner string, baseline model.Baseline, request model.ResolveRequest,
) (model.Environment, error) {
	digest := request.Digest
	request.Digest = ""
	want, err := model.Hash(request)
	if err != nil {
		return model.Environment{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	candidates := m.records
	if digest != "" {
		rec := m.records[digest]
		if rec == nil {
			return model.Environment{}, ErrNotFound
		}
		candidates = map[string]*record{digest: rec}
	}
	key := ownerKey(owner)
	var found *ownerAccess
	var ready model.Environment
	for id, rec := range candidates {
		if err := ctx.Err(); err != nil {
			return model.Environment{}, err
		}
		access := rec.Owners[key]
		if access == nil || !rec.Prepared || access.Environment.Baseline.Digest != baseline.Digest {
			continue
		}
		env := access.Environment
		got, err := model.Hash(model.ResolveRequest{
			Baseline: env.Baseline.ID, Resources: env.Resources, Provided: env.Provided, Requires: env.Requires,
		})
		if err != nil {
			return model.Environment{}, err
		}
		if got != want {
			continue
		}
		if _, _, err := m.authorizeLocked(owner, id); err != nil {
			continue
		}
		view := m.viewLocked(rec, access)
		if !view.Ready {
			continue
		}
		if found != nil {
			return model.Environment{}, errors.New(
				"multiple ready environments match this request, specify the locked digest",
			)
		}
		found, ready = access, view
	}
	if found == nil {
		if digest != "" {
			return model.Environment{}, ErrNotFound
		}
		return model.Environment{}, m.cfg.ResourceAccess(true).Preparation.Err()
	}
	found.Used = time.Now().UTC()
	return ready, nil
}
