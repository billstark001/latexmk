package protocol

// Availability is a decision about a particular operation, not a live quota
// counter. Its code and retryability also appear in admission errors.
type Availability struct {
	State     string `json:"state"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	Retryable bool   `json:"retryable"`
}

func (a *Availability) Error() string { return a.Message }

func (a Availability) Err() error {
	if a.State == "enabled" {
		return nil
	}
	return &a
}

// ResourcePolicy contains only operator controls. Do not put policy or
// instantaneous readiness in a baseline, lock spec or environment digest.
type ResourcePolicy struct {
	Mode               string `json:"mode"`
	ArchiveUploads     bool   `json:"archiveUploads"`
	ArchiveDownloads   bool   `json:"archiveDownloads"`
	RequirePinnedIndex bool   `json:"requirePinnedIndex"`
}

type ResourceAccess struct {
	Policy           ResourcePolicy `json:"policy"`
	Environments     Availability   `json:"environments"`
	Preparation      Availability   `json:"preparation"`
	ArchiveUploads   Availability   `json:"archiveUploads"`
	ArchiveDownloads Availability   `json:"archiveDownloads"`
	PackageIndex     Availability   `json:"packageIndex"`
}

type ReuseCapabilities struct {
	Portable   Availability `json:"portable"`
	Checkpoint Availability `json:"checkpoint"`
	Realtime   Availability `json:"realtime"`
}
