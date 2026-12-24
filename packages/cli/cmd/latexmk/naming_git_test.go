package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/billstark001/latexmk/packages/cli/internal/naming"
)

func gitNamingProject(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_DATE", "2024-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2025-02-28T18:03:04Z")
	namingGit(t, repo, "init", "--quiet")
	project := filepath.Join(repo, "paper")
	writePublicationFiles(t, map[string]string{
		filepath.Join(project, "main.tex"):   "source",
		filepath.Join(project, ".gitignore"): "ignored.tex\n",
	})
	namingGit(t, repo, "add", "paper")
	namingGit(t, repo, "commit", "--quiet", "-m", "initial")
	t.Chdir(project)
	return project
}

func TestGitBuildTimeAndDirtyScope(t *testing.T) {
	project := gitNamingProject(t)
	writePublicationFiles(t, map[string]string{"../sibling.tex": "unrelated", "ignored.tex": "ignored"})
	invocation := newNameInvocation()
	invocation.at = time.Date(2026, 5, 6, 17, 30, 0, 0, time.UTC)
	invocation.now = func() time.Time { return invocation.at.Add(time.Hour) }
	frozen := compileOptions{
		projectRoot: project, entry: "main.tex", invocation: invocation, nameTimeZone: "Asia/Shanghai",
		pdfTemplate: "{git.commitTime:compact}-" +
			`{git.dirty ? datetime:go:20060102_1504 | git.commitTime:go:20060102_1504}{git.dirty ? "-d" | ""}.pdf`,
	}
	if err := preparePDFNaming(&frozen); err != nil {
		t.Fatal(err)
	}
	defer frozen.naming.previewLease.Close()
	perBuild := frozen
	perBuild.nameScope = "build"
	check := func(opts compileOptions, want string) {
		t.Helper()
		build, err := prepareBuildNaming(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer releaseBuildNaming(build)
		if build.pdfExport != want {
			t.Fatalf("got %q, want %q", build.pdfExport, want)
		}
	}
	const clean = "20250301T020304-20250301_0203.pdf"
	const dirty = "20250301T020304-20260507_0230-d.pdf"
	check(frozen, clean)
	writePublicationFiles(t, map[string]string{"new file.tex": "untracked"})
	check(frozen, clean)
	check(perBuild, dirty)
	if err := os.Remove("new file.tex"); err != nil {
		t.Fatal(err)
	}
	check(perBuild, clean)
	writePublicationFiles(t, map[string]string{"main.tex": "updated"})
	check(perBuild, dirty)
	namingGit(t, project, "add", "main.tex")
	check(perBuild, dirty)
	t.Setenv("GIT_COMMITTER_DATE", "2025-03-02T09:00:00Z")
	namingGit(t, project, "commit", "--quiet", "-m", "second")
	check(perBuild, "20250302T170000-20250302_1700.pdf")
	if got, err := renderName(context.Background(), frozen.naming.template, frozen); err != nil || got != clean {
		t.Fatalf("invocation snapshot changed: %q %v", got, err)
	}
}

func TestGitNameRenderAndPack(t *testing.T) {
	project := gitNamingProject(t)
	hash := namingGit(t, project, "rev-parse", "HEAD")
	const source = `{git.commit:8}-{git.commitTime:date}-{git.dirty}{git.dirty ? "-draft" | "-final"}.zip`
	code, stdout, stderr := captureCommandOutput(t, func() int {
		return run([]string{"latexmk", "name", "render", "main.tex", "--name-timezone=UTC", "--template", source})
	})
	if code != 0 || strings.TrimSpace(stdout) != hash[:8]+"-2025-02-28-false-final.zip" {
		t.Fatalf("clean preview: %d %s %s", code, stdout, stderr)
	}
	writePublicationFiles(t, map[string]string{"main.tex": "edited"})
	code, stdout, stderr = captureCommandOutput(t, func() int {
		return run([]string{"latexmk", "pack", "main.tex", "--name-timezone=UTC", "--output-template", source})
	})
	if code != 0 {
		t.Fatalf("dirty pack: %d %s %s", code, stdout, stderr)
	}
	if files := readPackZIP(t, hash[:8]+"-2025-02-28-true-draft.zip"); files["main.tex"] != "edited" {
		t.Fatal(files)
	}
}

func TestConditionalOutputChecksOnlySelectedFragments(t *testing.T) {
	project := gitNamingProject(t)
	invocation := newNameInvocation()
	opts := compileOptions{projectRoot: project, entry: "main.tex", invocation: invocation}
	for _, source := range []string{
		`paper{git.dirty ? "" | "/extra"}.pdf`,
		`paper{git.dirty ? "" | datetime:go:15:04:05}.pdf`,
	} {
		template, err := naming.Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := renderName(t.Context(), template, opts); err != nil {
			t.Fatalf("text preview failed: %v", err)
		}
		if _, err := renderOutputName(t.Context(), template, opts); err == nil {
			t.Fatalf("unsafe filename fragment accepted in %s", source)
		}
	}
	template, err := naming.Parse(`{git.dirty ? target | entry.stem}{git.dirty ? "/extra" | ""}.pdf`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := renderOutputName(t.Context(), template, opts); err != nil || got != "main.pdf" {
		t.Fatalf("unselected operands affected export: %q %v", got, err)
	}
	writePublicationFiles(t, map[string]string{"main.tex": "edit"})
	opts.invocation = newNameInvocation()
	template, err = naming.Parse(`{git.dirty ? datetime | git.commitTime}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renderName(t.Context(), template, opts); err != nil {
		t.Fatal(err)
	}
	if !opts.invocation.git[project].commitTime.IsZero() {
		t.Fatal("read Git commit time for an unselected branch")
	}
}

func TestGitDirtyRecognizesOnlyUnchangedUntrackedExports(t *testing.T) {
	project := gitNamingProject(t)
	t.Setenv("LATEXMK_CLI_RESOURCE_CACHE_DIR", filepath.Join(project, "archives"))
	const source = `release/paper{git.dirty ? "-d" | ""}.zip`
	const clean, dirty = "release/paper.zip", "release/paper-d.zip"
	code, stdout, stderr := captureCommandOutput(t, func() int {
		return run([]string{"latexmk", "pack", "main.tex", "--output-template", source})
	})
	if code != 0 {
		t.Fatalf("clean pack: %d %s %s", code, stdout, stderr)
	}
	archive, err := os.ReadFile(clean)
	if err != nil || len(archive) == 0 {
		t.Fatalf("missing clean ZIP: %v", err)
	}
	check := func(want string) {
		t.Helper()
		code, stdout, stderr := captureCommandOutput(t, func() int {
			return run([]string{"latexmk", "name", "render", "main.tex", "--template", source})
		})
		if code != 0 || strings.TrimSpace(stdout) != want {
			t.Fatalf("want %q, got %d %q %s", want, code, stdout, stderr)
		}
	}
	writePublicationFiles(t, map[string]string{
		".latexmk-cache/project-id":          "project",
		".latexmk-resources.lock.json.guard": "",
		".latexmk-live/current.json":         "{}",
		"archives/locked.tar.xz":             "cached",
	})
	check(clean)
	writePublicationFiles(t, map[string]string{"figure.pdf": "untracked source"})
	check(dirty)
	if err := os.Remove("figure.pdf"); err != nil {
		t.Fatal(err)
	}
	archive[0] ^= 1
	if err := os.WriteFile(clean, archive, 0600); err != nil {
		t.Fatal(err)
	}
	check(dirty)

	// Restoring the original published bytes must not hide a tracked edit.
	writePublicationFiles(t, map[string]string{clean: "checked-in placeholder"})
	namingGit(t, project, "add", "-f", clean)
	namingGit(t, project, "commit", "--quiet", "-m", "track archive")
	archive[0] ^= 1
	if err := os.WriteFile(clean, archive, 0600); err != nil {
		t.Fatal(err)
	}
	check(dirty)
}

func TestGitNamingRejectsMixedCommitAndStatus(t *testing.T) {
	project := gitNamingProject(t)
	opts := compileOptions{
		projectRoot:  project,
		entry:        "main.tex",
		invocation:   newNameInvocation(),
		nameTimeZone: "UTC",
	}
	render := func(source string) (string, error) {
		t.Helper()
		template, err := naming.Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		return renderName(context.Background(), template, opts)
	}
	if _, err := render("{git.commit}"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_COMMITTER_DATE", "2025-03-02T09:00:00Z")
	namingGit(t, project, "commit", "--quiet", "--allow-empty", "-m", "move HEAD")
	if got, err := render("{git.commitTime:compact}"); err != nil || got != "20250228T180304" {
		t.Fatalf("commit time no longer describes captured hash: %q %v", got, err)
	}
	if got, err := render("{git.commit:8}-{git.dirty}"); err == nil {
		t.Fatalf("combined old commit with current status: %q", got)
	}
}

func TestGitNamingRequiresCommitOnlyWhenUsed(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	check := func(t *testing.T) {
		opts := compileOptions{projectRoot: root, entry: "main.tex", invocation: newNameInvocation()}
		for _, source := range []string{"{entry.stem}", "{git.dirty}", "{git.commitTime}"} {
			template, err := naming.Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			got, err := renderName(context.Background(), template, opts)
			if (err == nil) != (source == "{entry.stem}") {
				t.Fatalf("%s rendered %q, error %v", source, got, err)
			}
		}
	}
	t.Run("outside repository", check)
	namingGit(t, root, "init", "--quiet")
	t.Run("unborn HEAD", check)
}
