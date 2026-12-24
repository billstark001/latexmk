package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/billstark001/latexmk/packages/server/internal/jobs"
	"github.com/billstark001/latexmk/packages/server/internal/metadata"
	"github.com/billstark001/latexmk/packages/shared/protocol"
)

// A selected baseline changes the execution context, never the shared limits.
// The inventory is fixed at startup. Local readiness is evaluated on request.
func (s *Server) capabilities(id string) protocol.Capabilities {
	cfg := s.cfg
	access := cfg.ResourceAccess(false)
	if baseline, ok := s.baselines[id]; ok && s.environments != nil {
		cfg.RunnerImage, cfg.Engines = baseline.Image, baseline.Engines
		access = s.environments.ResourceAccess(baseline)
	}
	return metadata.Effective(cfg, id, access, s.jobs.Admission())
}

func (s *Server) metadata(c *gin.Context) {
	meta := s.meta
	id := "default" // Controller used by requests without an environment digest.
	if values, ok := c.GetQueryArray("baseline"); ok {
		if _, err := s.auth.Authenticate(c.Request); err != nil {
			writeError(c, http.StatusUnauthorized, err.Error())
			return
		}
		if !s.resourceService(c) {
			return
		}
		if len(values) != 1 || values[0] == "" {
			writeError(c, http.StatusBadRequest, "baseline must be specified once")
			return
		}
		id = values[0]
		baseline, found := s.baselines[id]
		if !found {
			writeError(c, http.StatusNotFound, "baseline not found")
			return
		}
		meta.Toolchain = baseline.Toolchain
	}
	meta.Capabilities = s.capabilities(id)
	meta.Timestamp = time.Now().UTC()
	c.JSON(http.StatusOK, meta)
}

// Reads, lease renewals and cleanup are not admissions.
func (s *Server) admit(c *gin.Context) {
	writePolicyError(c, s.jobs.Admission().Err())
}

func writePolicyError(c *gin.Context, err error) bool {
	var decision *protocol.Availability
	if !errors.As(err, &decision) {
		return false
	}
	status := http.StatusUnprocessableEntity
	switch decision.State {
	case "disabled":
		status = http.StatusForbidden
	case "unavailable":
		status = http.StatusServiceUnavailable
	}
	c.AbortWithStatusJSON(status, gin.H{
		"error": decision.Message, "code": decision.Code, "state": decision.State, "retryable": decision.Retryable,
	})
	return true
}

func writeAdmissionError(c *gin.Context, status int, err error) {
	if writePolicyError(c, err) {
		return
	}
	var code string
	switch {
	case errors.Is(err, jobs.ErrSessionCapacity):
		code = "realtime_capacity"
	case errors.Is(err, jobs.ErrQueueCapacity):
		code = "queue_capacity"
	case errors.Is(err, jobs.ErrRevisionRate):
		code = "revision_rate"
	}
	if code != "" {
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": err.Error(), "code": code, "retryable": true})
		return
	}
	writeError(c, status, err.Error())
}
