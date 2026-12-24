// Package protocol defines the remote compiler wire format used by the CLI.
package protocol

import (
	"encoding/json"
	"time"
)

// Version identifies the current content-addressed upload/job wire protocol.
const Version = 2

// DefaultJobListLimit is the page size when GET /v1/jobs omits limit.
const DefaultJobListLimit = 50

// MaxJobListLimit bounds a single job-list response.
const MaxJobListLimit = 200

type AuxiliaryOptions struct {
	Local     string `json:"local,omitempty"`
	ServerTTL string `json:"serverTTL,omitempty"`
	Server    string `json:"server,omitempty"`
}

// CompileCache describes server-side warm-start state, not a cached PDF.
type CompileCache struct {
	ColdRetry     bool   `json:"coldRetry,omitempty"`
	Status        string `json:"status"`
	Reason        string `json:"reason,omitempty"`
	RestoredFiles int    `json:"restoredFiles"`
	StoredFiles   int    `json:"storedFiles"`
	Warning       string `json:"warning,omitempty"`
}

type CompileRequest struct {
	EnvironmentDigest  string           `json:"environmentDigest,omitempty"`
	Auxiliary          AuxiliaryOptions `json:"auxiliary,omitempty"`
	ProtocolVersion    int              `json:"protocolVersion"`
	Entry              string           `json:"entry"`
	Engine             string           `json:"engine"`
	Interaction        string           `json:"interaction"`
	Synctex            bool             `json:"synctex"`
	HaltOnError        bool             `json:"haltOnError"`
	FileLineError      bool             `json:"fileLineError"`
	ShellEscape        bool             `json:"shellEscape"`
	JobName            string           `json:"jobName,omitempty"`
	Force              bool             `json:"force,omitempty"`
	Quiet              bool             `json:"quiet,omitempty"`
	RecordInputs       bool             `json:"recordInputs,omitempty"`
	DetectMissingFiles bool             `json:"detectMissingFiles,omitempty"`
}

type Artifact struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Kind   string `json:"kind,omitempty"`
}

type CompileResult struct {
	EnvironmentDigest  string        `json:"environmentDigest,omitempty"`
	SessionID          string        `json:"sessionId,omitempty"`
	Revision           uint64        `json:"revision,omitempty"`
	SourceRoot         string        `json:"sourceRoot,omitempty"`
	WorkspaceReuse     bool          `json:"workspaceReuse,omitempty"`
	AuxiliaryExpiresAt *time.Time    `json:"auxiliaryExpiresAt,omitempty"`
	CompileCache       *CompileCache `json:"compileCache,omitempty"`
	ProtocolVersion    int           `json:"protocolVersion"`
	RequestID          string        `json:"requestId"`
	Success            bool          `json:"success"`
	ExitCode           int           `json:"exitCode"`
	TimedOut           bool          `json:"timedOut"`
	DurationMS         int64         `json:"durationMs"`
	Entry              string        `json:"entry"`
	Engine             string        `json:"engine"`
	ServerVersion      string        `json:"serverVersion"`
	ImageProfile       string        `json:"imageProfile"`
	Artifacts          []Artifact    `json:"artifacts"`
	InputFiles         []string      `json:"inputFiles,omitempty"`
	NeedsFiles         []string      `json:"needsFiles,omitempty"`
	StdoutTruncated    bool          `json:"stdoutTruncated"`
	StderrTruncated    bool          `json:"stderrTruncated"`
	Error              string        `json:"error,omitempty"`
}

type ProjectFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type UploadPlanRequest struct {
	ProjectID string         `json:"projectId"`
	Request   CompileRequest `json:"request"`
	Files     []ProjectFile  `json:"files"`
}

type UploadPlan struct {
	UploadID  string    `json:"uploadId"`
	Missing   []string  `json:"missing"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type SessionRequest struct {
	IdempotencyKey string         `json:"idempotencyKey"`
	ProjectID      string         `json:"projectId"`
	Request        CompileRequest `json:"request"`
	Workspace      string         `json:"workspace"`
}

type RevisionRequest struct {
	UploadID       string `json:"uploadId"`
	BaseRevision   uint64 `json:"baseRevision"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// Session is an ephemeral, owner-scoped scheduling lease. Jobs and snapshots remain immutable.
type Session struct {
	ID                  string    `json:"id"`
	ProjectID           string    `json:"projectId"`
	Workspace           string    `json:"workspace"`
	Revision            uint64    `json:"revision"`
	LatestJobID         string    `json:"latestJobId,omitempty"`
	RunningJobID        string    `json:"runningJobId,omitempty"`
	PendingJobID        string    `json:"pendingJobId,omitempty"`
	LastSuccessfulJobID string    `json:"lastSuccessfulJobId,omitempty"`
	EventSequence       uint64    `json:"eventSequence"`
	ExpiresAt           time.Time `json:"expiresAt"`
}

type SessionEvent struct {
	Sequence uint64 `json:"sequence"`
	Type     string `json:"type"`
	Revision uint64 `json:"revision"`
	JobID    string `json:"jobId,omitempty"`
	Status   string `json:"status,omitempty"`
}

type Job struct {
	SessionID  string         `json:"sessionId,omitempty"`
	Revision   uint64         `json:"revision,omitempty"`
	ID         string         `json:"id"`
	ProjectID  string         `json:"projectId"`
	SnapshotID string         `json:"snapshotId,omitempty"`
	Status     string         `json:"status"`
	CreatedAt  time.Time      `json:"createdAt"`
	StartedAt  *time.Time     `json:"startedAt,omitempty"`
	FinishedAt *time.Time     `json:"finishedAt,omitempty"`
	Result     *CompileResult `json:"result,omitempty"`
	Error      string         `json:"error,omitempty"`
}

type CleanupReport struct {
	ActiveSessions     []string `json:"activeSessions,omitempty"`
	CompileCaches      int      `json:"compileCaches,omitempty"`
	CompileCacheBytes  int64    `json:"compileCacheBytes,omitempty"`
	CompileCacheDigest string   `json:"compileCacheDigest,omitempty"`
	ProjectID          string   `json:"projectId"`
	Scope              string   `json:"scope"`
	DryRun             bool     `json:"dryRun"`
	PlanDigest         string   `json:"planDigest,omitempty"`
	SnapshotPresent    bool     `json:"snapshotPresent"`
	SnapshotFiles      int      `json:"snapshotFiles"`
	SnapshotBytes      int64    `json:"snapshotBytes"`
	Jobs               int      `json:"jobs"`
	Results            int      `json:"results"`
	ResultBytes        int64    `json:"resultBytes"`
	ReclaimedBytes     int64    `json:"reclaimedBytes"`
	ActiveJobs         []string `json:"activeJobs,omitempty"`
}

type Metadata struct {
	ProtocolVersion int               `json:"protocolVersion"`
	Service         string            `json:"service"`
	Version         string            `json:"version"`
	Commit          string            `json:"commit"`
	BuildDate       string            `json:"buildDate"`
	ImageProfile    string            `json:"imageProfile"`
	AuthMode        string            `json:"authMode"`
	Database        string            `json:"database"`
	Capabilities    Capabilities      `json:"capabilities"`
	Toolchain       map[string]string `json:"toolchain"`
	Runtime         map[string]string `json:"runtime"`
	Timestamp       time.Time         `json:"timestamp"`
}

type Capabilities struct {
	Baseline                string             `json:"baseline,omitempty"`
	Resources               *ResourceAccess    `json:"resources,omitempty"`
	Reuse                   *ReuseCapabilities `json:"reuse,omitempty"`
	Admission               *Availability      `json:"admission,omitempty"`
	ResourceEnvironments    bool               `json:"resourceEnvironments"`
	ResourceArchiveUploads  bool               `json:"resourceArchiveUploads"`
	PublicationVerification bool               `json:"publicationVerification"`
	RealtimeSessions        bool               `json:"realtimeSessions"`
	IsolatedWorkspaces      bool               `json:"isolatedWorkspaces"`
	MaxRealtimeSessions     int                `json:"maxRealtimeSessions"`
	SessionTTLMS            int64              `json:"sessionTtlMs"`
	CompileCache            bool               `json:"compileCache"`
	MaxCompileCacheBytes    int64              `json:"maxCompileCacheBytes"`
	AuxiliaryRetention      bool               `json:"auxiliaryRetention"`
	CompileCacheRetentionMS int64              `json:"compileCacheRetentionMs"`
	Engines                 []string           `json:"engines"`
	MaxUploadBytes          int64              `json:"maxUploadBytes"`
	MaxExpandedBytes        int64              `json:"maxExpandedBytes"`
	MaxFiles                int                `json:"maxFiles"`
	MaxArtifactBytes        int64              `json:"maxArtifactBytes"`
	CompileTimeoutMS        int64              `json:"compileTimeoutMs"`
	MaxConcurrent           int                `json:"maxConcurrentCompiles"`
	ShellEscapeAllowed      bool               `json:"shellEscapeAllowed"`
	ProjectRCFilesRead      bool               `json:"projectRcFilesRead"`
	PersistentWorkspace     bool               `json:"persistentWorkspace"`
	IncrementalUpload       bool               `json:"incrementalUpload"`
	QueuedJobs              bool               `json:"queuedJobs"`
	DependencyInputs        bool               `json:"dependencyInputs"`
	NeedsFiles              bool               `json:"needsFiles"`
	MaxQueuedJobs           int                `json:"maxQueuedJobs"`
	MaxStateBytes           int64              `json:"maxStateBytes"`
	MaxUploadSessions       int                `json:"maxUploadSessions"`
	ResultRetentionMS       int64              `json:"resultRetentionMs"`
	SnapshotRetentionMS     int64              `json:"snapshotRetentionMs"`
	BlobRetentionMS         int64              `json:"blobRetentionMs"`
	RemoteCleanup           bool               `json:"remoteCleanup"`
}

// MarshalJSON omits an unspecified auxiliary policy and preserves explicit choices.
func (r CompileRequest) MarshalJSON() ([]byte, error) {
	type plain CompileRequest
	var auxiliary *AuxiliaryOptions
	if r.Auxiliary.Server != "" || r.Auxiliary.Local != "" || r.Auxiliary.ServerTTL != "" {
		auxiliary = &r.Auxiliary
	}
	return json.Marshal(struct {
		*plain
		Auxiliary *AuxiliaryOptions `json:"auxiliary,omitempty"`
	}{(*plain)(&r), auxiliary})
}
