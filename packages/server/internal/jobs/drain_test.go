package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/billstark001/latexmk/packages/server/internal/compile"
	"github.com/billstark001/latexmk/packages/server/internal/project"
	"github.com/billstark001/latexmk/packages/shared/protocol"
)

func TestDrainFinishesAcceptedRevisionsAndPortableCache(t *testing.T) {
	ctx := t.Context()
	m, req := sessionManager(t)
	m.cfg.MaxCompileCacheBytes = 1 << 16
	m.cfg.CompileCacheRetention = time.Hour
	m.runner = compile.NewRunner(m.cfg)
	var err error
	m.projects, err = project.New(m.cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Request.Auxiliary.Server = "reuse"
	bin := t.TempDir()
	script := `#!/bin/sh
if test -f main.aux; then echo warm; fi
echo saved > main.aux
cat main.tex > main.pdf
printf 'INPUT main.tex\nOUTPUT main.pdf\nOUTPUT main.aux\n' > main.fls
`
	if err := os.WriteFile(filepath.Join(bin, "latexmk"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	s, err := m.CreateSession(ctx, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.SubmitRevision(ctx, "owner", s.ID, planRevision(t, m, req, "first", 0))
	if err != nil {
		t.Fatal(err)
	}
	running := m.takeSession(<-m.queue)
	if running != first.ID {
		t.Fatal(running)
	}
	second, err := m.SubmitRevision(ctx, "owner", s.ID, planRevision(t, m, req, "second", 1))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	m.BeginDrain(deadline)
	m.BeginDrain(deadline.Add(time.Hour))
	renewed, err := m.RenewSession(ctx, "owner", s.ID)
	if err != nil || !renewed.ExpiresAt.Equal(deadline) {
		t.Fatalf("lease escaped drain deadline %+v %v", renewed, err)
	}
	check := func(err error) {
		t.Helper()
		var a *protocol.Availability
		if !errors.As(err, &a) || a.Code != "server_draining" || !a.Retryable {
			t.Fatalf("drain returned %v", err)
		}
	}
	_, err = m.CreateSession(ctx, "owner", req)
	check(err)
	_, err = m.SubmitRevision(ctx, "owner", s.ID, protocol.RevisionRequest{IdempotencyKey: "revision-key-00000003"})
	check(err)
	snap := commitTestSnapshot(t, m.projects, req.Request, []byte("not accepted"))
	_, err = m.Enqueue(ctx, snap.OwnerID, snap, req.Request)
	check(err)
	m.run(ctx, 1, running)
	if len(m.queue) != 1 || m.takeSession(<-m.queue) != second.ID {
		t.Fatal("accepted revision was not scheduled")
	}
	m.run(ctx, 1, second.ID)
	for _, job := range []protocol.Job{first, second} {
		_, state, err := m.ResultPath(ctx, "owner", job.ID)
		if err != nil || state.Status != "succeeded" || state.Result.CompileCache == nil ||
			state.Result.CompileCache.StoredFiles != 1 {
			t.Fatalf("fresh session did not save portable state %+v %v", state, err)
		}
		if job.ID == second.ID && state.Result.CompileCache.RestoredFiles != 1 {
			t.Fatal("no portable restore", state.Result.CompileCache)
		}
	}
	if err := m.CloseSession(ctx, "owner", s.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.CancelRemaining(ctx); err != nil {
		t.Fatal(err)
	}
	if len(m.publications) != 0 {
		t.Fatal("publication leak")
	}
}

func TestDrainTimeoutCancelsRunningPendingAndOrdinary(t *testing.T) {
	m, req := sessionManager(t)
	ctx := t.Context()
	s, err := m.CreateSession(ctx, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.SubmitRevision(ctx, "owner", s.ID, planRevision(t, m, req, "a", 0))
	if err != nil {
		t.Fatal(err)
	}
	if m.takeSession(<-m.queue) != a.ID {
		t.Fatal("not scheduled")
	}
	running, err := m.load(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	running.Job.Status = "running"
	if ok, err := m.transition(ctx, running, "queued"); !ok || err != nil {
		t.Fatal(err)
	}
	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	m.active[a.ID] = cancel
	b, err := m.SubmitRevision(ctx, "owner", s.ID, planRevision(t, m, req, "b", 1))
	if err != nil {
		t.Fatal(err)
	}
	snap := commitTestSnapshot(t, m.projects, req.Request, []byte("ordinary"))
	c, err := m.Enqueue(ctx, snap.OwnerID, snap, req.Request)
	if err != nil {
		t.Fatal(err)
	}
	m.BeginDrain(time.Now())
	if _, err := m.RenewSession(ctx, "owner", s.ID); err == nil {
		t.Fatal("renewed lease past drain deadline")
	}
	if err := m.CancelRemaining(ctx); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(jobCtx.Err(), context.Canceled) {
		t.Fatal("worker context not cancelled")
	}
	completed, ok := m.finish(ctx, running, &protocol.CompileResult{Success: true}, "", true)
	if ok || completed.Job.Status != "cancelled" {
		t.Fatal("late success after cancellation")
	}
	m.finishSession(ctx, completed)
	m.endPublication(a.ID)
	for id, owner := range map[string]string{a.ID: "owner", b.ID: "owner", c.ID: snap.OwnerID} {
		state, err := m.Get(ctx, owner, id)
		if err != nil || state.Status != "cancelled" || state.Error != drainMessage {
			t.Fatalf("not cancelled: %+v %v", state, err)
		}
	}
	if len(m.publications) != 0 || m.queued != 0 || m.sessions[s.ID].state.PendingJobID != "" {
		t.Fatal("queued jobs survived deadline")
	}
}

func TestDrainDeadlineWinsBeforeShutdownSweep(t *testing.T) {
	m, req := sessionManager(t)
	snapshot := commitTestSnapshot(t, m.projects, req.Request, []byte("late"))
	job, err := m.Enqueue(t.Context(), snapshot.OwnerID, snapshot, req.Request)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := m.load(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Job.Status = "running"
	if ok, err := m.transition(t.Context(), rec, "queued"); !ok || err != nil {
		t.Fatal(err)
	}
	m.BeginDrain(time.Now())
	terminal, publish := m.finish(t.Context(), rec, &protocol.CompileResult{Success: true}, "", true)
	if publish || terminal.Job.Status != "cancelled" || terminal.Job.Error != drainMessage ||
		terminal.Job.Result != nil {
		t.Fatalf("late completion won: %+v", terminal.Job)
	}
	m.endPublication(job.ID)
}

func TestDrainCutoffBetweenClaimAndWorkerStart(t *testing.T) {
	m, req := sessionManager(t)
	ctx := t.Context()
	session, err := m.CreateSession(ctx, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	job, err := m.SubmitRevision(ctx, "owner", session.ID, planRevision(t, m, req, "claimed", 0))
	if err != nil {
		t.Fatal(err)
	}
	if m.takeSession(<-m.queue) != job.ID {
		t.Fatal("revision was not claimed")
	}
	worker, stop := context.WithCancel(ctx)
	m.BeginDrain(time.Now())
	stop()
	m.run(worker, 1, job.ID)
	if m.publications[job.ID] == nil {
		t.Fatal("worker dropped the queued revision before durable cancellation")
	}
	if err := m.CancelRemaining(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := m.Get(ctx, "owner", job.ID)
	if err != nil || state.Status != "cancelled" || state.Error != drainMessage ||
		m.sessions[session.ID].state.RunningJobID != "" || len(m.publications) != 0 || m.queued != 0 {
		t.Fatalf("claimed revision survived drain: %+v %v", state, err)
	}
}
