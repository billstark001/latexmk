package resources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/billstark001/latexmk/packages/server/internal/config"
	"github.com/billstark001/latexmk/packages/shared/protocol"
	model "github.com/billstark001/latexmk/packages/shared/resources"
)

func reloadResources(t *testing.T, cfg config.Config) *Manager {
	t.Helper()
	manager, err := New(cfg, protocol.Metadata{})
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func checkPolicyFailure(t *testing.T, err error, want protocol.Availability) {
	t.Helper()
	var denied *protocol.Availability
	if !errors.As(err, &denied) || *denied != want || want.Code == "" || want.State == "enabled" {
		t.Fatalf("policy failure = %v, want %+v", err, want)
	}
}

func TestExistingOnlyRequiresReadyOwnerAndExactManifest(t *testing.T) {
	m := testManager(t)
	request := resourceRequest("owner data", "data")
	ready := uploadResource(t, m, "alice", request, "owner data")
	// Bob has resolved the same manifest but has never uploaded its private bytes.
	if _, err := m.Resolve(t.Context(), "bob", request); err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(m.dir, "records", ready.Digest+".json")
	stored, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := m.cfg
	cfg.ResourcePolicy.Mode = "existing"
	cfg.ResourceCacheBytes, cfg.ResourceOwnerBytes = 1, 1
	m = reloadResources(t, cfg)
	access := m.ResourceAccess(ready.Baseline)
	if access.Environments.Err() != nil || access.Preparation.State != "disabled" {
		t.Fatal(access)
	}
	for range cap(m.prepares) {
		m.prepares <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, digest := range []string{"", ready.Digest} {
		request.Digest = digest
		got, err := m.Resolve(ctx, "alice", request)
		if err != nil || !got.Ready || got.Digest != ready.Digest {
			t.Fatalf("authorized resolution required provisioning: %+v %v", got, err)
		}
		if _, err := m.Resolve(ctx, "bob", request); err == nil {
			t.Fatal("another owner's file proof was reused")
		}
	}
	got, err := m.Prepare(ctx, "alice", ready.Digest)
	if err != nil || !got.Ready || got.Digest != ready.Digest {
		t.Fatalf("ready no-op waited for a slot or reserved disk: %+v %v", got, err)
	}
	if _, err := m.Resolve(ctx, "mallory", request); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unowned digest disclosed: %v", err)
	}
	if _, err := m.Inspect("mallory", ready.Digest); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolution created an owner grant: %v", err)
	}
	_, err = m.Prepare(ctx, "bob", ready.Digest)
	checkPolicyFailure(t, err, access.Preparation)
	err = m.PutBlob(ctx, "bob", ready.Digest, request.Resources[0].Files[0].SHA256, strings.NewReader("owner data"))
	checkPolicyFailure(t, err, access.Preparation)
	request.Resources[0].Redistribution = "deny"
	if _, err := m.Resolve(ctx, "alice", request); !errors.Is(err, ErrNotFound) {
		t.Fatalf("changed export policy accepted for the same locked identity: %v", err)
	}
	request.Digest = ""
	_, err = m.Resolve(ctx, "mallory", request)
	checkPolicyFailure(t, err, access.Preparation)
	_, err = m.Resolve(ctx, "alice", resourceRequest("missing", "data"))
	checkPolicyFailure(t, err, access.Preparation)
	if err := m.Sweep(time.Now().Add(2 * cfg.ResourceRetention)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(recordPath); err != nil || !bytes.Equal(data, stored) || m.reserved != 0 {
		t.Fatalf("read-only use modified cache state: %v", err)
	}
	lease, err := m.Pin("alice", ready.Digest)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()

	// A changed runtime under the same ID invalidates both resolution and
	// no-op preparation, even though the old cache remains on disk.
	cfg.Engines = []string{"lualatex"}
	changed := reloadResources(t, cfg)
	if _, err := changed.Prepare(t.Context(), "alice", ready.Digest); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no-op accepted a retired baseline: %v", err)
	}
	request = resourceRequest("owner data", "data")
	request.Digest = ready.Digest
	if _, err := changed.Resolve(t.Context(), "alice", request); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock accepted a retired baseline: %v", err)
	}
}

func TestExistingLockSelectsOneOfMultipleReadyPackageClosures(t *testing.T) {
	m := testManager(t)
	var locks []string
	for _, content := range []string{"first archive", "second archive"} {
		env := archiveEnvironment(t, m, []byte(content))
		rec := m.records[env.Digest]
		access := rec.Owners[ownerKey("alice")]
		// Match the default export policy assigned by NormalizeRequest.
		access.Environment.Resources[0].Redistribution = "unknown"
		if err := m.publishPreparedLocked(rec, access, completedPackageTree(t, m)); err != nil {
			t.Fatal(err)
		}
		locks = append(locks, env.Digest)
	}
	cfg := m.cfg
	cfg.ResourcePolicy.Mode = "existing"
	m = reloadResources(t, cfg)
	req := model.ResolveRequest{
		Resources: []model.Resource{{ID: "algorithms", Type: "texlive", Packages: []string{"algorithms"}}},
	}
	if _, err := m.Resolve(t.Context(), "alice", req); err == nil {
		t.Fatal("ambiguous package set silently selected a revision")
	}
	for _, digest := range locks {
		req.Digest = digest
		resolved, err := m.Resolve(t.Context(), "alice", req)
		if err != nil || resolved.Digest != digest || !resolved.Ready {
			t.Fatalf("locked revision changed: %+v %v", resolved, err)
		}
	}
}

func TestResourceShutdownLeavesOwnerAndCacheIntact(t *testing.T) {
	m := testManager(t)
	request := resourceRequest("persisted", "texmf")
	ready := uploadResource(t, m, "alice", request, "persisted")
	cfg := m.cfg
	cfg.ResourcePolicy.Mode = "disabled"
	offline := reloadResources(t, cfg)
	access := offline.ResourceAccess(ready.Baseline)
	_, err := offline.Resolve(t.Context(), "alice", request)
	checkPolicyFailure(t, err, access.Environments)
	_, err = offline.Inspect("alice", ready.Digest)
	checkPolicyFailure(t, err, access.Environments)
	_, err = offline.Prepare(t.Context(), "alice", ready.Digest)
	checkPolicyFailure(t, err, access.Preparation)
	_, err = offline.Pin("alice", ready.Digest)
	checkPolicyFailure(t, err, access.Environments)
	if err := offline.Sweep(time.Now().Add(2 * cfg.ResourceRetention)); err != nil {
		t.Fatal(err)
	}
	lease, err := reloadResources(t, m.cfg).Pin("alice", ready.Digest)
	if err != nil {
		t.Fatalf("disabled deployment removed prepared state: %v", err)
	}
	lease.Release()
}

func TestResourceIndexAdmissionMatchesBaselineDiscovery(t *testing.T) {
	m := testManager(t)
	m.cfg.ResourcePolicy = protocol.ResourcePolicy{Mode: "prepare", RequirePinnedIndex: true}
	baseline := m.List()[0]
	baseline.Packages = []model.Package{{Name: "installed", Revision: 1}}
	if _, err := m.resolvePackages(t.Context(), baseline, []string{"installed"}); err != nil {
		t.Fatal(err)
	}
	for range cap(m.prepares) {
		m.prepares <- struct{}{}
	}
	check := func(code string) {
		t.Helper()
		available := m.ResourceAccess(baseline).PackageIndex
		if available.Code != code {
			t.Fatalf("wrong index status: %+v", available)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		_, err := m.resolvePackages(ctx, baseline, []string{"additional"})
		checkPolicyFailure(t, err, available)
	}
	check("resource_index_required")
	m.cfg.ResourcePolicy.RequirePinnedIndex = false
	check("resource_runtime_unavailable")
	baseline.Image = "another-runtime"
	check("resource_package_unsupported")
	baseline.Image = ""
	baseline.TexliveYear = 2026
	baseline.Repository = "https://snapshot.example/2026/01/01/tlnet"
	m.cfg.ResourcePackageIndex = &model.PinnedPackageIndex{
		Version:     1,
		Path:        filepath.Join(t.TempDir(), "missing"),
		SHA256:      strings.Repeat("a", 64),
		Repository:  baseline.Repository,
		TexliveYear: 2026,
	}
	check("resource_index_unavailable")
	baseline.TexliveYear = 2025
	check("resource_index_invalid")
}

func TestPinnedIndexAndVerifiedUploadsPrepareWithoutArchiveEgress(t *testing.T) {
	xz, err := exec.LookPath("xz")
	if err != nil {
		t.Skip("xz is required for archive validation")
	}
	tools := t.TempDir()
	// Exercise the real index parser, compressed archive validation, admission
	// and tree publication. Stand in only for the external TeX installation.
	const tool = `#!/bin/sh
set -eu
if [ "$1" = "--version" ]; then echo "TeX Live 2026"; exit; fi
test "$1" = --usermode && test "$2" = --usertree
case "$4" in
  init-usertree) mkdir -p "$3/tlpkg" ;;
  option) ;;
  install)
    test "$5" = --no-depends-at-all && test "$6" = --file && test -s "$7"
    printf 'name algorithms\nrevision 42\n\n' > "$3/tlpkg/texlive.tlpdb"
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(tools, "tlmgr"), []byte(tool), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+filepath.Dir(xz))
	raw := packageTar(t, []packageTarMember{
		{name: "tlpkg/tlpobj/algorithms.tlpobj", body: packageFixture("algorithms", 42)},
		{name: "tex/latex/algorithms/algorithm.sty", body: "macro"},
	})
	cmd := exec.CommandContext(t.Context(), xz, "--compress", "--stdout", "-0")
	cmd.Stdin = bytes.NewReader(raw)
	archive, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	checksum := sha512.Sum512(archive)
	sha := hex.EncodeToString(checksum[:])
	indexData := []byte(strings.Replace(packageFixture("algorithms", 42), strings.Repeat("a", 128), sha, 1))
	indexHash := sha256.Sum256(indexData)
	cfg := testManager(t).cfg
	const repository = "https://snapshot.example/2026/01/01/tlnet"
	indexFile := filepath.Join(cfg.ResourceInventoryDir, "remote.tlpdb")
	if err := os.WriteFile(indexFile, indexData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(cfg.ResourceInventoryDir, "texlive-repository.txt"),
		[]byte(repository),
		0600,
	); err != nil {
		t.Fatal(err)
	}
	cfg.ResourcePolicy = protocol.ResourcePolicy{Mode: "prepare", ArchiveUploads: true, RequirePinnedIndex: true}
	cfg.ResourcePackageIndex = &model.PinnedPackageIndex{
		Version:     1,
		Path:        indexFile,
		SHA256:      hex.EncodeToString(indexHash[:]),
		Repository:  repository,
		TexliveYear: 2026,
	}
	m := reloadResources(t, cfg)
	request := model.ResolveRequest{
		Resources: []model.Resource{{ID: "tex", Type: "texlive", Packages: []string{"algorithms"}}},
	}
	env, err := m.Resolve(t.Context(), "alice", request)
	if err != nil || len(env.Packages) != 1 || env.Packages[0].Checksum != sha {
		t.Fatalf("pinned resolution failed: %+v %v", env, err)
	}
	access := m.ResourceAccess(env.Baseline)
	if access.ArchiveUploads.Err() != nil || access.PackageIndex.Err() != nil {
		t.Fatal(access)
	}
	_, err = m.Prepare(t.Context(), "alice", env.Digest)
	checkPolicyFailure(t, err, access.ArchiveDownloads)
	upload := func(owner string, data []byte) error {
		return m.PutPackageArchive(t.Context(), owner, env.Digest, sha, int64(len(data)), bytes.NewReader(data))
	}
	if err := upload("bob", archive); !errors.Is(err, ErrNotFound) {
		t.Fatalf("upload bypassed owner authorization: %v", err)
	}
	if err := upload("alice", []byte("corrupt")); !errors.Is(err, ErrArchiveChecksum) {
		t.Fatalf("upload bypassed checksum: %v", err)
	}
	if err := upload("alice", archive); err != nil {
		t.Fatal(err)
	}
	cfg.ResourcePolicy.ArchiveUploads = false
	m = reloadResources(t, cfg)
	_, err = m.PackageArchives(t.Context(), "alice", env.Digest)
	checkPolicyFailure(t, err, m.ResourceAccess(env.Baseline).ArchiveUploads)
	checkPolicyFailure(t, upload("alice", archive), m.ResourceAccess(env.Baseline).ArchiveUploads)
	ready, err := m.Prepare(t.Context(), "alice", env.Digest)
	if err != nil || !ready.Ready || ready.Digest != env.Digest {
		t.Fatalf("cache-only preparation: %+v %v", ready, err)
	}
	cfg.ResourcePolicy.Mode = "existing"
	cfg.ResourcePackageIndex = nil
	if err := os.Remove(indexFile); err != nil {
		t.Fatal(err)
	}
	m = reloadResources(t, cfg)
	for range cap(m.prepares) {
		m.prepares <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, digest := range []string{"", env.Digest} {
		request.Digest = digest
		resolved, err := m.Resolve(ctx, "alice", request)
		if err != nil || !resolved.Ready || resolved.Digest != ready.Digest {
			t.Fatalf("existing package resolution: %+v %v", resolved, err)
		}
	}
	if _, err := m.Prepare(ctx, "alice", env.Digest); err != nil {
		t.Fatal(err)
	}
	lease, err := m.Pin("alice", env.Digest)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
}
