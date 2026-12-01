package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	projectarchive "github.com/billstark001/latexmk/packages/cli/internal/archive"
	"github.com/billstark001/latexmk/packages/cli/internal/client"
	"github.com/billstark001/latexmk/packages/cli/internal/dependency"
	"github.com/billstark001/latexmk/packages/shared/protocol"
)

const reloadLiveSettings = -20

var errLiveSettingsChanged = errors.New("realtime settings changed")
var errLiveEventStateChanged = errors.New("session event does not match its job")

func runLive(c *client.Client, request protocol.CompileRequest, opts compileOptions) (code int) {
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancelCause(signalCtx)
	defer cancel(nil)
	defer func() {
		if errors.Is(context.Cause(ctx), errLiveSettingsChanged) {
			code = reloadLiveSettings
		}
	}()
	timing := newLiveTiming()
	started := timing.start()
	operation, finish := context.WithTimeout(ctx, opts.timeout)
	meta, err := c.Metadata(operation)
	finish()
	timing.record(started, liveTimingEvent{Event: "metadata", OK: err == nil})
	if err != nil {
		return fail(err)
	}
	if !meta.Capabilities.RealtimeSessions {
		return fail(&client.CapabilityError{Capability: "realtime sessions"})
	}
	if err := c.ValidateRealtimeRequest(request, meta); err != nil {
		return fail(err)
	}
	request.RecordInputs = meta.Capabilities.DependencyInputs
	request.DetectMissingFiles = meta.Capabilities.NeedsFiles && (c.UploadMode == "" || c.UploadMode == "auto")
	mode := "fresh"
	if request.Auxiliary.Server == "reuse" {
		mode = "reuse"
	}
	observation := observeLive(ctx, c, request, opts, cancel, timing)
	creationKey, err := liveIdempotencyKey()
	if err != nil {
		return fail(err)
	}
	for ctx.Err() == nil {
		operation, finish := context.WithTimeout(ctx, opts.timeout)
		started := timing.start()
		session, err := c.CreateSession(
			operation,
			protocol.SessionRequest{
				ProjectID:      c.ProjectID,
				Request:        request,
				Workspace:      mode,
				IdempotencyKey: creationKey,
			},
		)
		finish()
		timing.record(started, liveTimingEvent{Event: "session_create", SessionID: session.ID, OK: err == nil})
		if err != nil {
			if permanentLiveError(err) {
				return fail(err)
			}
			terminalFprintln(os.Stderr, "latexmk: session connection failed; retrying:", err)
			if !waitForContext(ctx, 2*time.Second) {
				return 0
			}
			continue
		}
		terminalFprintf(os.Stderr, "latexmk: realtime session %s (%s workspace)\n", session.ID, mode)
		code := runLiveSession(ctx, c, request, opts, meta, session, observation)
		cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
		if err := c.CloseSession(cleanup, session.ID); err != nil {
			var failure *client.HTTPError
			if !errors.As(err, &failure) || failure.StatusCode != http.StatusNotFound {
				terminalFprintln(os.Stderr, "latexmk: session closure failed; waiting for lease expiry:", err)
			}
		}
		finish()
		if code != -1 {
			return code
		}
		terminalFprintln(os.Stderr, "latexmk: session ended; reconnecting with a fresh source snapshot")
		creationKey, err = liveIdempotencyKey()
		if err != nil {
			return fail(err)
		}
	}
	return 0
}

func runLiveSession(
	parent context.Context,
	c *client.Client,
	request protocol.CompileRequest,
	opts compileOptions,
	meta protocol.Metadata,
	session protocol.Session,
	observation liveObservation,
) int {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	timing := observation.timing
	events := observeSession(ctx, c, session.ID, timing)
	pollInterval := 5 * time.Second
	if ttl := meta.Capabilities.SessionTTLMS; ttl > 0 && ttl < 15_000 {
		pollInterval = max(time.Millisecond, time.Duration(ttl)*time.Millisecond/3)
	}
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	leaseErrors := observeSessionLease(ctx, c, session.ID, pollInterval, opts.timeout)
	verify := time.NewTicker(30 * time.Second)
	defer verify.Stop()
	// A buffered signal coalesces changes while snapshot capture/upload is active.
	trigger := make(chan struct{}, 1)
	trigger <- struct{}{}
	var lastFiles []projectarchive.File
	var pending *client.PreparedRevision
	var pendingFiles []projectarchive.File
	var pendingExport compileOptions
	revisionExports := make(map[string]compileOptions)
	pruneExports := func(state protocol.Session) {
		for id := range revisionExports {
			if id != state.RunningJobID && id != state.PendingJobID &&
				id != state.LastSuccessfulJobID && id != state.LatestJobID {
				releaseBuildNaming(revisionExports[id])
				delete(revisionExports, id)
			}
		}
	}
	var captured *client.CapturedSnapshot
	defer func() {
		releaseBuildNaming(pendingExport)
		for _, exported := range revisionExports {
			releaseBuildNaming(exported)
		}
		if captured != nil {
			_ = captured.Close()
		}
	}()
	dirty := true
	recovery := client.MissingFileRecovery{}
	publishedJobID, diagnosticJobID := "", ""
	displayed := uint64(0)
	var attempt, pendingAttempt uint64
	conflicts := 0
	submit := func(submitTrigger string) error {
		operation, finish := context.WithTimeout(ctx, opts.timeout)
		defer finish()
		attempt++
		timing.record(time.Time{}, liveTimingEvent{
			Event: "submit_start", SessionID: session.ID, Attempt: attempt, Trigger: submitTrigger, OK: true,
		})
		acceptPending := func() error {
			started := timing.start()
			job, err := c.CommitRevision(operation, *pending)
			timing.record(started, liveTimingEvent{
				Event: "commit", SessionID: pending.SessionID, JobID: job.ID, Revision: job.Revision,
				Attempt: pendingAttempt, OK: err == nil,
			})
			if err != nil {
				var failure *client.HTTPError
				if errors.As(err, &failure) && failure.StatusCode == http.StatusConflict {
					// A conflict definitively rejected this payload. Ambiguous
					// failures retain it unchanged for exact receipt replay.
					releaseBuildNaming(pendingExport)
					pending, pendingFiles = nil, nil
					pendingExport = compileOptions{}
					lastFiles = nil
					dirty = true
					started := timing.start()
					state, refreshErr := c.GetSession(operation, session.ID)
					timing.record(started, liveTimingEvent{
						Event: "submit_state", SessionID: session.ID, Attempt: attempt, OK: refreshErr == nil,
					})
					if refreshErr != nil {
						return refreshErr
					}
					session = state
					pruneExports(state)
					conflicts++
					if conflicts == 1 {
						select {
						case trigger <- struct{}{}:
						default:
						}
					}
				}
				return err
			}
			conflicts = 0
			// Receipt replay may resolve an older admission after a state read
			// has already confirmed a newer revision from another writer.
			if job.Revision >= session.Revision {
				session.Revision, session.LatestJobID = job.Revision, job.ID
			}
			revisionExports[job.ID] = pendingExport
			lastFiles = pendingFiles
			pending, pendingFiles = nil, nil
			pendingExport = compileOptions{}
			terminalFprintf(os.Stderr, "latexmk: submitted revision %d (%s)\n", job.Revision, job.ID)
			return nil
		}
		if pending != nil {
			if err := acceptPending(); err != nil {
				return err
			}
		}
		dirty = true
		var previous *projectarchive.Frozen
		if captured != nil {
			previous = captured.Frozen
		}
		capture := func() (*client.CapturedSnapshot, error) {
			started := timing.start()
			frozen, err := c.FreezeSnapshot(operation, request, recovery.Additional, meta, previous)
			timing.record(started, liveTimingEvent{
				Event: "capture", SessionID: session.ID, Attempt: attempt, OK: err == nil,
			})
			return frozen, err
		}
		frozen, err := capture()
		if err != nil {
			return err
		}
		if lastFiles != nil && !selectedFilesChanged(lastFiles, frozen.Files) {
			_ = frozen.Close()
			dirty = false
			return nil
		}
		// Only real source revisions capture a build-scoped name. A no-op
		// reconciliation must neither query Git nor retain a new output path.
		buildOptions, err := prepareBuildNaming(operation, opts)
		if err != nil {
			_ = frozen.Close()
			return err
		}
		keepReservation := false
		defer func() {
			if !keepReservation {
				releaseBuildNaming(buildOptions)
			}
		}()
		// A previously untracked file at this new destination must not become
		// source input. Re-capture with the newly reserved name excluded.
		for _, file := range frozen.Files {
			if opts.naming != nil && file.Path == buildOptions.pdfExport {
				_ = frozen.Close()
				frozen, err = capture()
				if err != nil {
					return err
				}
				break
			}
		}
		if err := recovery.ValidateCaptured(frozen.Files); err != nil {
			_ = frozen.Close()
			return err
		}
		if captured != nil {
			_ = captured.Close()
		}
		captured = frozen
		if lastFiles != nil && !selectedFilesChanged(lastFiles, frozen.Files) {
			dirty = false
			return nil
		}
		// Periodic reads usually prune these entries. Bound them even when a
		// proxy permits admissions while repeatedly failing state reads.
		if len(revisionExports) >= 64 {
			started := timing.start()
			state, err := c.GetSession(operation, session.ID)
			timing.record(started, liveTimingEvent{
				Event: "submit_state", SessionID: session.ID, Attempt: attempt, OK: err == nil,
			})
			if err != nil {
				return err
			}
			session = state
			pruneExports(state)
		}
		key, err := liveIdempotencyKey()
		if err != nil {
			return err
		}
		started := timing.start()
		prepared, err := c.PrepareRevision(operation, session, request, frozen.Frozen, key)
		timing.record(started, liveTimingEvent{
			Event: "upload", SessionID: session.ID, Attempt: attempt, OK: err == nil,
		})
		if err != nil {
			return err
		}
		pending = &prepared
		pendingAttempt = attempt
		pendingFiles = append([]projectarchive.File(nil), frozen.Files...)
		pendingExport = buildOptions
		keepReservation = true
		if err := acceptPending(); err != nil {
			return err
		}
		dirty = false
		return nil
	}
	report := func(reportTrigger string, event *protocol.SessionEvent) error {
		operation, finish := context.WithTimeout(ctx, opts.timeout)
		defer finish()
		state := session
		successID, diagnosticID := "", ""
		if event == nil {
			started := timing.start()
			var err error
			state, err = c.GetSession(operation, session.ID)
			var unreportedJob string
			if state.LastSuccessfulJobID != publishedJobID {
				unreportedJob = state.LastSuccessfulJobID
			}
			timing.record(started, liveTimingEvent{
				Event:     "report_state",
				SessionID: session.ID,
				JobID:     unreportedJob,
				Trigger:   reportTrigger,
				OK:        err == nil,
			})
			if err != nil {
				return err
			}
			session = state
			pruneExports(state)
			successID, diagnosticID = state.LastSuccessfulJobID, state.LatestJobID
		} else if event.Status == "succeeded" {
			successID = event.JobID
		} else if event.Status == "failed" {
			diagnosticID = event.JobID
		}
		// Deliver a completed success even if newer input is pending, but never move
		// backwards. Consumers can compare its revision with the session's wanted one.
		getJob := func(id string) (protocol.Job, error) {
			started := timing.start()
			job, err := c.GetJob(operation, id)
			timing.record(started, liveTimingEvent{
				Event: "result_metadata", SessionID: session.ID, JobID: id, Revision: job.Revision,
				Trigger: reportTrigger, OK: err == nil,
			})
			if err == nil && event != nil && (job.ID != event.JobID || job.SessionID != session.ID ||
				job.Revision != event.Revision || job.Status != event.Status) {
				return job, errLiveEventStateChanged
			}
			return job, err
		}
		if successID != "" && successID != publishedJobID {
			job, err := getJob(successID)
			if err != nil {
				return err
			}
			if job.Revision > displayed {
				started := timing.start()
				out, root, err := c.DownloadLiveResult(operation, job, request, opts.outDir)
				timing.record(started, liveTimingEvent{
					Event: "download_publish", SessionID: session.ID, JobID: job.ID, Revision: job.Revision,
					Trigger: reportTrigger, OK: err == nil && out.Result.Success,
				})
				if err != nil {
					return err
				}
				if out.Result.Success {
					publishedOptions := opts
					if opts.naming != nil {
						var ok bool
						publishedOptions, ok = revisionExports[job.ID]
						if !ok {
							return errors.New("published revision has no captured naming context")
						}
					}
					publishedOptions.outDir = root
					started = timing.start()
					err := exportPDF(publishedOptions, out)
					timing.record(started, liveTimingEvent{
						Event: "export", SessionID: session.ID, JobID: job.ID, Revision: job.Revision, OK: err == nil,
					})
					if err != nil {
						return err
					}
					releaseBuildNaming(publishedOptions)
					if len(out.Result.InputFiles) > 0 {
						if err := dependency.SaveCachedInputs(
							c.ProjectRoot,
							request.Entry,
							request.Engine, request.EnvironmentDigest,
							out.Result.InputFiles,
						); err != nil {
							terminalFprintln(os.Stderr, "latexmk: dependency cache:", err)
						}
					}
					terminalFprintf(
						os.Stderr,
						"latexmk: published revision %d (wanted %d), bundle: %s\n",
						job.Revision,
						state.Revision,
						root,
					)
					reportCompile(out, nil, opts)
					displayed = job.Revision
					publishedJobID = job.ID
				}
			}
		}
		if diagnosticID == "" || diagnosticID == publishedJobID || diagnosticID == diagnosticJobID {
			return nil
		}
		job, err := getJob(diagnosticID)
		if err != nil {
			return err
		}
		if job.Status != "failed" {
			return nil
		}
		terminalFprintf(os.Stderr, "latexmk: revision %d failed; retaining the last successful PDF\n", job.Revision)
		if job.Result == nil {
			terminalFprintln(os.Stderr, "latexmk:", job.Error)
			diagnosticJobID = job.ID
			return nil
		}
		started := timing.start()
		out, _, err := c.DownloadLiveResult(operation, job, request, opts.outDir)
		timing.record(started, liveTimingEvent{
			Event: "download_diagnostic", SessionID: session.ID, JobID: job.ID, Revision: job.Revision,
			Trigger: reportTrigger, OK: err == nil,
		})
		if err != nil {
			return err
		}
		reportCompile(out, nil, opts)
		diagnosticJobID = job.ID
		if request.DetectMissingFiles && len(out.Result.NeedsFiles) > 0 {
			allowed, err := c.ResolveMissingFiles(out.Result.NeedsFiles, lastFiles, &recovery)
			if err != nil {
				terminalFprintln(os.Stderr, "latexmk: missing-file recovery refused:", err)
				return nil
			}
			if len(allowed) > 0 {
				lastFiles = nil
				select {
				case trigger <- struct{}{}:
				default:
				}
			}
		}
		return nil
	}
	handle := func(err error) int {
		if err == nil {
			return -2
		}
		var failure *client.HTTPError
		if errors.As(err, &failure) && failure.StatusCode == http.StatusNotFound {
			return -1
		}
		if permanentLiveError(err) {
			return fail(err)
		}
		terminalFprintln(os.Stderr, "latexmk: realtime operation deferred:", err)
		return -2
	}
	for {
		select {
		case <-ctx.Done():
			return 0
		case err := <-leaseErrors:
			if code := handle(err); code != -2 {
				return code
			}
		case <-observation.reload:
			terminalFprintln(os.Stderr, "latexmk: settings changed; rebuilding the session")
			return reloadLiveSettings
		case err := <-observation.errors:
			return fail(err)
		case <-observation.changed:
			recovery.Rounds = 0
			if code := handle(submit("watch")); code != -2 {
				return code
			}
		case <-trigger:
			if code := handle(submit("initial_or_recovery")); code != -2 {
				return code
			}
		case <-verify.C:
			if code := handle(submit("verification")); code != -2 {
				return code
			}
		case <-poll.C:
			if code := handle(report("poll", nil)); code != -2 {
				return code
			}
			// Retry disconnected uploads even when no further editor event occurs.
			if dirty {
				if code := handle(submit("retry")); code != -2 {
					return code
				}
			}
		case event := <-events:
			if event.Type == "finished" && event.Revision > 0 && event.JobID != "" {
				if event.Status == "succeeded" && event.Revision <= displayed ||
					event.Status == "failed" && (event.Revision < session.Revision || event.JobID == diagnosticJobID) {
					continue
				}
			}
			_, hasNaming := revisionExports[event.JobID]
			direct := event.Type == "finished" && event.JobID != "" && event.Revision > 0 &&
				event.Revision <= session.Revision &&
				(event.Status == "succeeded" && (opts.naming == nil || hasNaming) ||
					event.Status == "failed" && event.JobID == session.LatestJobID)
			var err error
			if direct {
				err = report("event", &event)
			}
			var failure *client.HTTPError
			expiredJob := errors.As(err, &failure) && failure.StatusCode == http.StatusNotFound
			if !direct || errors.Is(err, errLiveEventStateChanged) || expiredJob {
				err = report("event", nil)
			}
			if code := handle(err); code != -2 {
				return code
			}
		}
	}
}

func liveIdempotencyKey() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(nonce[:]), nil
}

func permanentLiveError(err error) bool {
	var failure *client.HTTPError
	return errors.As(err, &failure) &&
		(failure.StatusCode == http.StatusUnauthorized || failure.StatusCode == http.StatusForbidden || failure.StatusCode == http.StatusBadRequest)
}
