package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/billstark001/latexmk/packages/cli/internal/exporthistory"
	"github.com/billstark001/latexmk/packages/cli/internal/naming"
	"github.com/billstark001/latexmk/packages/cli/internal/resources"
	"github.com/billstark001/latexmk/packages/shared/safefs"
)

// Git values are captured lazily per project. A hash-only template never scans
// the working tree. Later lookups must still describe the same commit.
type gitSnapshot struct {
	commit     string
	prefix     string
	commitTime time.Time
	dirty      bool
	statusRead bool
}

func (snapshot *gitSnapshot) value(
	ctx context.Context, opts compileOptions, name string, location *time.Location,
) (naming.Value, error) {
	root := opts.projectRoot
	if snapshot.commit == "" {
		output, err := namingGitOutput(
			ctx,
			root,
			maxGitPolicyPathBytes+256,
			"rev-parse",
			"--show-prefix",
			"--verify",
			"HEAD",
		)
		if err != nil {
			return nil, fmt.Errorf("read Git HEAD (Git and a repository with a commit are required): %w", err)
		}
		// The prefix can itself contain newlines. Porcelain paths are relative
		// to the repository, even when the project is only a subdirectory.
		output = strings.TrimSuffix(output, "\n")
		sep := strings.LastIndexByte(output, '\n')
		if sep < 0 {
			return nil, errors.New("invalid Git project prefix")
		}
		snapshot.prefix, snapshot.commit = output[:sep], output[sep+1:]
		if _, err := naming.Hash(snapshot.commit).Format(""); err != nil {
			return nil, err
		}
	}
	switch name {
	case "git.commit":
		return naming.Hash(snapshot.commit), nil
	case "git.dirty":
		if !snapshot.statusRead {
			dirty, err := gitProjectDirty(ctx, opts, *snapshot)
			if err != nil {
				return nil, fmt.Errorf("read git.dirty: %w", err)
			}
			snapshot.dirty, snapshot.statusRead = dirty, true
		}
		return naming.Bool(snapshot.dirty), nil
	case "git.commitTime":
		if snapshot.commitTime.IsZero() {
			output, err := namingGitOutput(ctx, root, 256,
				"show", "--no-patch", "--no-show-signature", "--no-notes", "--format=%ct", snapshot.commit, "--")
			if err != nil {
				return nil, fmt.Errorf("read git.commitTime: %w", err)
			}
			seconds, err := strconv.ParseInt(strings.TrimSpace(output), 10, 64)
			if err != nil {
				return nil, errors.New("invalid Git committer timestamp")
			}
			snapshot.commitTime = time.Unix(seconds, 0)
		}
		return naming.Time{Time: snapshot.commitTime.In(location)}, nil
	default:
		return nil, fmt.Errorf("unknown Git variable %q", name)
	}
}

func gitProjectDirty(ctx context.Context, opts compileOptions, snapshot gitSnapshot) (bool, error) {
	output, err := namingGitOutput(ctx, opts.projectRoot, 16<<20, "status", "--porcelain=v2", "-z",
		"--branch", "--no-ahead-behind", "--no-renames", "--untracked-files=all", "--", ".")
	if err != nil {
		return false, err
	}
	var head string
	var dirty bool
	var exports []string
	for record := range strings.SplitSeq(output, "\x00") {
		switch {
		case strings.HasPrefix(record, "# branch.oid "):
			head = strings.TrimPrefix(record, "# branch.oid ")
		case record == "", strings.HasPrefix(record, "# "), dirty:
			continue
		case strings.HasPrefix(record, "? "):
			name, ok := strings.CutPrefix(record[2:], snapshot.prefix)
			if !ok {
				return false, errors.New("unexpected Git path outside project")
			}
			if namingStateFile(opts, name) {
				continue
			}
			if ext := path.Ext(name); !strings.EqualFold(ext, ".pdf") && !strings.EqualFold(ext, ".zip") {
				dirty = true
				continue
			}
			exports = append(exports, name)
		default:
			// Tracked edits, staged additions, deletions and conflicts always count.
			dirty = true
		}
	}
	if head != snapshot.commit {
		return false, errors.New("cannot capture Git status after HEAD changed")
	}
	if dirty || len(exports) == 0 {
		return dirty, nil
	}
	unchanged, err := exporthistory.AllUnchanged(ctx, opts.projectRoot, exports)
	return !unchanged, err
}

func namingStateFile(opts compileOptions, name string) bool {
	if strings.HasPrefix(name, ".latexmk-cache/") || safefs.IsStagedName(path.Base(name)) ||
		name == resources.LockName(opts.resourceOptions.LockFile)+".guard" {
		return true
	}
	absolute := filepath.Join(opts.projectRoot, filepath.FromSlash(name))
	for _, dir := range []string{opts.resourceCache.Directory, filepath.Join(opts.outDir, ".latexmk-live")} {
		// Rel respects Windows path casing. Different volumes cannot overlap.
		if dir == "" {
			continue
		}
		if rel, err := filepath.Rel(dir, absolute); err == nil && rel != "." && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

type gitNameOutput struct {
	strings.Builder
	limit int
}

func (w *gitNameOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.Len() {
		return 0, errors.New("output from Git exceeds the naming limit")
	}
	return w.Builder.Write(p)
}

func namingGitOutput(ctx context.Context, root string, limit int, args ...string) (string, error) {
	operation, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(operation, "git", append([]string{"--no-optional-locks", "-C", root}, args...)...)
	output := &gitNameOutput{limit: limit}
	cmd.Stdout, cmd.Stderr = output, io.Discard
	if err := cmd.Run(); err != nil {
		return "", errors.Join(operation.Err(), err)
	}
	return output.String(), nil
}
