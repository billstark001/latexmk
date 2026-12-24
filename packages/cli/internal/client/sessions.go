package client

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	projectarchive "github.com/billstark001/latexmk/packages/cli/internal/archive"
	"github.com/billstark001/latexmk/packages/cli/internal/dependency"
	"github.com/billstark001/latexmk/packages/shared/protocol"
)

func (c *Client) CreateSession(ctx context.Context, req protocol.SessionRequest) (protocol.Session, error) {
	var session protocol.Session
	err := c.jsonRequest(ctx, http.MethodPost, "/v1/sessions", req, &session)
	return session, err
}
func (c *Client) GetSession(ctx context.Context, id string) (protocol.Session, error) {
	var session protocol.Session
	err := c.jsonRequest(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(id), nil, &session)
	return session, err
}
func (c *Client) CloseSession(ctx context.Context, id string) error {
	return c.jsonRequest(ctx, http.MethodDelete, "/v1/sessions/"+url.PathEscape(id), nil, nil)
}

func (c *Client) RenewSession(ctx context.Context, id string) (protocol.Session, error) {
	var session protocol.Session
	err := c.jsonRequest(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/lease", nil, &session)
	return session, err
}

// CapturedSnapshot owns the immutable source spool and its selection diagnostics.
type CapturedSnapshot struct {
	*projectarchive.Frozen
	Warnings []string
}

// FreezeSnapshot reevaluates upload policy before and after source capture.
// Membership changes discard the spool rather than uploading stale policy.
func (c *Client) FreezeSnapshot(
	ctx context.Context,
	request protocol.CompileRequest,
	additional []string,
	meta protocol.Metadata,
	previous *projectarchive.Frozen,
) (*CapturedSnapshot, error) {
	selection, err := c.selectFiles(request.Entry, request.Engine, additional, false)
	if err != nil {
		return nil, err
	}
	return c.freezeSelection(ctx, request, additional, selection, meta, previous)
}

func (c *Client) freezeSelection(
	ctx context.Context,
	request protocol.CompileRequest,
	additional []string,
	selection dependency.Result,
	meta protocol.Metadata,
	previous *projectarchive.Frozen,
) (*CapturedSnapshot, error) {
	_, warnings, err := describeSelection(selection)
	if err != nil {
		return nil, err
	}
	maxFiles, maxBytes := 20_000, int64(2<<30)
	if meta.Capabilities.MaxFiles > 0 {
		maxFiles = min(maxFiles, meta.Capabilities.MaxFiles)
	}
	if meta.Capabilities.MaxExpandedBytes > 0 {
		maxBytes = min(maxBytes, meta.Capabilities.MaxExpandedBytes)
	}
	frozen, err := projectarchive.Freeze(
		ctx,
		selection.Files,
		maxFiles,
		maxBytes,
		previous,
	)
	if err != nil {
		return nil, err
	}
	current, err := c.selectFiles(request.Entry, request.Engine, additional, false)
	if err != nil {
		_ = frozen.Close()
		return nil, err
	}
	if _, _, err := describeSelection(current); err != nil {
		_ = frozen.Close()
		return nil, err
	}
	paths := make(map[string]bool, len(current.Files))
	for _, file := range current.Files {
		paths[file.Path] = true
	}
	if len(paths) != len(frozen.Files) {
		_ = frozen.Close()
		return nil, errors.New("file selection changed while capturing the snapshot")
	}
	for _, file := range frozen.Files {
		if !paths[file.Path] {
			_ = frozen.Close()
			return nil, errors.New("upload policy changed while capturing the snapshot")
		}
	}
	return &CapturedSnapshot{Frozen: frozen, Warnings: warnings}, nil
}

// PreparedRevision survives an ambiguous HTTP response. Replaying the exact
// upload ID, base revision and key resolves acceptance without submitting twice.
type PreparedRevision struct {
	SessionID string
	Payload   protocol.RevisionRequest
}

func (c *Client) PrepareRevision(
	ctx context.Context,
	session protocol.Session,
	request protocol.CompileRequest,
	frozen *projectarchive.Frozen,
	key string,
) (PreparedRevision, error) {
	plan, err := c.uploadManifest(ctx, request, frozen.Files)
	if err != nil {
		return PreparedRevision{}, err
	}
	return PreparedRevision{
		SessionID: session.ID,
		Payload: protocol.RevisionRequest{
			UploadID:       plan.UploadID,
			BaseRevision:   session.Revision,
			IdempotencyKey: key,
		},
	}, nil
}

func (c *Client) CommitRevision(ctx context.Context, prepared PreparedRevision) (protocol.Job, error) {
	var job protocol.Job
	err := c.jsonRequest(
		ctx,
		http.MethodPost,
		"/v1/sessions/"+url.PathEscape(prepared.SessionID)+"/revisions",
		prepared.Payload,
		&job,
	)
	return job, err
}

// StreamSessionEvents is bounded by its context, and uses a separate HTTP client
// lifetime so status subscriptions cannot exhaust an ordinary compile timeout.
// Each JSON event is limited to 64 KiB. EOF discards an incomplete final event.
// receive runs synchronously and must return promptly to allow cancellation.
func (c *Client) StreamSessionEvents(
	ctx context.Context,
	id string,
	after uint64,
	receive func(protocol.SessionEvent),
) error {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		c.BaseURL+"/v1/sessions/"+url.PathEscape(id)+"/events",
		nil,
	)
	if err != nil {
		return err
	}
	c.decorate(req)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Last-Event-ID", strconv.FormatUint(after, 10))
	stream := *c.HTTP
	stream.Timeout = 0
	resp, err := stream.Do(req)
	if err != nil {
		return c.failedRequest(req, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return c.readHTTPError(resp)
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return c.responseError(resp, "unexpected_event_content_type", nil)
	}
	err = readSessionEvents(resp.Body, after, receive)
	if err != nil && !errors.Is(err, io.EOF) {
		return c.responseError(resp, "invalid_event_stream", err)
	}
	return err
}

func (c *Client) ValidateRealtimeRequest(
	request protocol.CompileRequest,
	workspace string,
	meta protocol.Metadata,
) error {
	if workspace != "fresh" && workspace != "reuse" {
		return errors.New("invalid realtime workspace")
	}
	if workspace == "reuse" && request.Auxiliary.Server != "reuse" {
		return errors.New("checkpoint workspace requires auxiliary reuse")
	}
	if err := validateResourceCapability(request, meta); err != nil {
		return err
	}
	reuse := meta.Capabilities.Reuse
	if reuse != nil {
		if err := reuse.Realtime.Err(); err != nil {
			return err
		}
	}
	if !meta.Capabilities.RealtimeSessions {
		return &CapabilityError{Capability: "realtime sessions"}
	}
	if err := validateAuxiliaryCapability(request, meta); err != nil {
		return err
	}
	isolated := meta.Capabilities.IsolatedWorkspaces
	if c.SelectedBaseline != nil {
		isolated = c.SelectedBaseline.Image != ""
	}
	if request.Auxiliary.Server == "reuse" {
		if workspace == "fresh" {
			// Older servers could accept this combination but ignore reuse.
			if reuse == nil {
				return &CapabilityError{Capability: "portable realtime auxiliary reuse"}
			}
			if err := reuse.Portable.Err(); err != nil {
				return err
			}
		} else if reuse != nil {
			if err := reuse.Checkpoint.Err(); err != nil {
				return err
			}
		}
		if !meta.Capabilities.CompileCache {
			return &CapabilityError{Capability: "server compile cache"}
		}
		if workspace == "reuse" && !isolated {
			return &CapabilityError{Capability: "isolated reusable workspaces"}
		}
	}
	return validateRuntime(request, meta.Capabilities, isolated)
}
