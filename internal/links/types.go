// Package links manages cross-platform runtime repository link templates,
// machine-local overrides, on-demand discovery caching, safe directory mounts,
// and .git/info/exclude entries.
package links

import "time"

const (
	// StateVersion is the schema version persisted in <stateDir>/links/<digest>.json.
	StateVersion = 1

	// StatusActive indicates a link is explicitly activated and its binding is healthy.
	StatusActive = "active"
	// StatusAvailable indicates a candidate points to a valid Git root and is ready to activate.
	StatusAvailable = "available"
	// StatusMissing indicates the resolved path does not currently exist on disk (or platform is unset).
	StatusMissing = "missing"
	// StatusDisabled indicates the template is explicitly disabled on this machine via linkOverrides.
	StatusDisabled = "disabled"
	// StatusStale indicates rules/overrides/resolved path changed after the last check or activation.
	StatusStale = "stale"
	// StatusDrifted indicates an active binding no longer matches the mount point or real Git root.
	StatusDrifted = "drifted"
	// StatusInvalid indicates a configuration, variable expansion, Git-root, or conflict error.
	StatusInvalid = "invalid"
	// StatusLegacy indicates a legacy local-only entry from agent-repos.local.yaml links.
	StatusLegacy = "legacy"

	// MountKindSymlink denotes a POSIX directory symlink.
	MountKindSymlink = "symlink"
	// MountKindJunction denotes a Windows NTFS directory junction.
	MountKindJunction = "junction"
	// MountKindVirtual denotes a CLI-only virtual link without a workspace directory mount.
	MountKindVirtual = "virtual"

	// HitLayerOverrideDisabled indicates disabled via local linkOverrides.
	HitLayerOverrideDisabled = "override-disabled"
	// HitLayerOverride indicates path selected from local linkOverrides.
	HitLayerOverride = "override"
	// HitLayerDefault indicates path selected from template path.default.
	HitLayerDefault = "default"
	// HitLayerNone indicates no path matched the current platform.
	HitLayerNone = "none"
	// HitLayerLegacy indicates a legacy local-only links entry.
	HitLayerLegacy = "legacy"

	osWindows      = "windows"
	actionConflict = "conflict"
	actionUpdate   = "update"
	actionError    = "error"
)

// StateFile is persisted per workspace under <stateDir>/links/<digest>.json.
type StateFile struct {
	Version   int                   `json:"version"`
	Workspace string                `json:"workspace"`
	UpdatedAt time.Time             `json:"updatedAt"`
	Entries   map[string]EntryState `json:"entries"`
}

// EntryState stores the cached discovery probe and optional active binding for one link key.
type EntryState struct {
	Key             string    `json:"key"`
	Kind            string    `json:"kind,omitempty"`
	RuleFingerprint string    `json:"ruleFingerprint"`
	HitLayer        string    `json:"hitLayer,omitempty"`
	RawPath         string    `json:"rawPath,omitempty"`
	ResolvedPath    string    `json:"resolvedPath,omitempty"`
	RealPath        string    `json:"realPath,omitempty"`
	Mount           bool      `json:"mount"`
	Policy          string    `json:"policy"`
	Status          string    `json:"status"`
	Reason          string    `json:"reason,omitempty"`
	CheckedAt       time.Time `json:"checkedAt,omitzero"`

	Active        bool      `json:"active"`
	ActivatedAt   time.Time `json:"activatedAt,omitzero"`
	BoundRealPath string    `json:"boundRealPath,omitempty"`
	BoundMount    bool      `json:"boundMount,omitempty"`
	MountKind     string    `json:"mountKind,omitempty"`
}

// ActiveBinding represents an explicitly activated runtime repository or directory link ready to be
// attached to workspace discovery.
type ActiveBinding struct {
	Key        string
	Kind       string // "repo" (default) or "dir"
	Dir        string
	RealPath   string
	Branch     string
	Remote     string
	Desc       string
	Tags       []string
	Policy     string
	Mounted    bool
	LinkStatus string // "active", "drifted", or "stale"
	LinkError  string
	GitDir     string // Pre-verified absolute git-dir when available
	TimedOut   bool   // True when binding verification hit the per-repo timeout
}

// ListEntry describes one link entry returned by `agent-repos links list`.
type ListEntry struct {
	Key          string     `json:"key"`
	Kind         string     `json:"kind,omitempty"`
	Source       string     `json:"source"` // "template", "override", or "legacy"
	Status       string     `json:"status"`
	Active       bool       `json:"active"`
	HitLayer     string     `json:"hitLayer,omitempty"`
	RawPath      string     `json:"rawPath,omitempty"`
	ResolvedPath string     `json:"resolvedPath,omitempty"`
	RealPath     string     `json:"realPath,omitempty"`
	Mount        bool       `json:"mount"`
	MountKind    string     `json:"mountKind,omitempty"`
	Policy       string     `json:"policy"`
	Branch       string     `json:"branch,omitempty"`
	Remote       string     `json:"remote,omitempty"`
	Desc         string     `json:"desc,omitempty"`
	Tags         []string   `json:"tags,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	CheckedAt    *time.Time `json:"checkedAt,omitempty"`
	ActivatedAt  *time.Time `json:"activatedAt,omitempty"`
}

// ScanReport summarizes `agent-repos links scan`.
type ScanReport struct {
	Workspace string      `json:"workspace"`
	CheckedAt time.Time   `json:"checkedAt"`
	Entries   []ListEntry `json:"entries"`
}

// ApplyItem describes the planned or executed action for one link key in `links apply`.
type ApplyItem struct {
	Key          string `json:"key"`
	Kind         string `json:"kind,omitempty"`
	Action       string `json:"action"` // activate, rebind, update, unchanged, skip_missing, skip_disabled, conflict, error
	Status       string `json:"status"`
	HitLayer     string `json:"hitLayer,omitempty"`
	RawPath      string `json:"rawPath,omitempty"`
	ResolvedPath string `json:"resolvedPath,omitempty"`
	RealPath     string `json:"realPath,omitempty"`
	Mount        bool   `json:"mount"`
	MountKind    string `json:"mountKind,omitempty"`
	Policy       string `json:"policy"`
	Reason       string `json:"reason,omitempty"`
}

// ApplyReport summarizes `agent-repos links apply [--dry-run]`.
type ApplyReport struct {
	Workspace     string      `json:"workspace"`
	DryRun        bool        `json:"dryRun"`
	Success       bool        `json:"success"`
	Items         []ApplyItem `json:"items"`
	ExcludeSynced bool        `json:"excludeSynced,omitempty"`
}

// RemoveItem describes one link removed (or previewed for removal) by `links remove`.
type RemoveItem struct {
	Key           string `json:"key"`
	Action        string `json:"action"` // remove, skip_inactive, conflict, error
	BoundRealPath string `json:"boundRealPath,omitempty"`
	MountRemoved  bool   `json:"mountRemoved,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// RemoveReport summarizes `agent-repos links remove [--dry-run]`.
type RemoveReport struct {
	Workspace     string       `json:"workspace"`
	DryRun        bool         `json:"dryRun"`
	Success       bool         `json:"success"`
	Items         []RemoveItem `json:"items"`
	ExcludeSynced bool         `json:"excludeSynced,omitempty"`
}

// DoctorIssue describes one diagnostic finding from `links doctor`.
type DoctorIssue struct {
	Key      string `json:"key,omitempty"`
	Severity string `json:"severity"` // "error" or "warn"
	Code     string `json:"code"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
}

// DoctorReport summarizes `agent-repos links doctor`.
type DoctorReport struct {
	Workspace string        `json:"workspace"`
	OK        bool          `json:"ok"`
	Entries   []ListEntry   `json:"entries"`
	Issues    []DoctorIssue `json:"issues"`
}
