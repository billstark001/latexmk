package jobs

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/billstark001/latexmk/packages/shared/protocol"
)

const drainMessage = "server drain deadline reached"

// Admission is independent of worker cancellation. Existing revisions still
// need the scheduler and the result publication barrier during a drain.
func (m *Manager) Admission() protocol.Availability {
	if m.drainDeadline.Load() != nil {
		return protocol.Availability{State: "unavailable", Code: "server_draining",
			Message: "server is draining and no longer accepts new work", Retryable: true}
	}
	return protocol.Availability{State: "enabled"}
}

// BeginDrain closes admission once without waiting for a database operation
// holding admissionMu. A renewal or repeated signal cannot move the cutoff.
func (m *Manager) BeginDrain(deadline time.Time) {
	m.drainDeadline.CompareAndSwap(nil, &deadline)
}

func (m *Manager) drainExpired() bool {
	deadline := m.drainDeadline.Load()
	return deadline != nil && !time.Now().Before(*deadline)
}

// CancelRemaining interrupts all active workers before waiting for durable
// transitions. Publication gates also cover queued and recovered work.
func (m *Manager) CancelRemaining(ctx context.Context) error {
	m.admissionMu.Lock()
	defer m.admissionMu.Unlock()
	for _, cancel := range m.active {
		cancel()
	}
	m.mu.Lock()
	ids := slices.Collect(maps.Keys(m.publications))
	m.mu.Unlock()
	var failures []error
	for _, id := range ids {
		rec, err := m.load(ctx, id)
		if err == nil && !isTerminal(rec.Job.Status) {
			now := time.Now().UTC()
			previous := rec.Job.Status
			rec.Job.Status, rec.Job.FinishedAt, rec.Job.Error = "cancelled", &now, drainMessage
			var changed bool
			changed, err = m.transition(ctx, rec, previous)
			if changed && previous == "queued" {
				m.releaseJobInputs(rec)
				m.endPublication(id)
				if s := m.sessions[rec.Job.SessionID]; s != nil {
					// A worker may have claimed the revision immediately
					// before the cutoff, while its durable status is queued.
					if s.state.PendingJobID == id {
						s.state.PendingJobID = ""
					}
					if s.state.RunningJobID == id {
						s.state.RunningJobID = ""
					}
					m.publishSessionLocked(s, "finished", rec.Job)
				}
			}
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
