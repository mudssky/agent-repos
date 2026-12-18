package workspace

import "time"

// BatchEventKind identifies the lifecycle stage of a batch operation progress event.
type BatchEventKind string

const (
	// BatchEventPhase announces entering a new execution phase (e.g. fetch, fast-forward, push).
	BatchEventPhase BatchEventKind = "phase"
	// BatchEventItemStart reports that a worker began processing one repository.
	BatchEventItemStart BatchEventKind = "item_start"
	// BatchEventItemDone reports that a worker finished processing one repository.
	BatchEventItemDone BatchEventKind = "item_done"
)

// Canonical phase identifiers shared across workspace, ops, and ui progress renderers.
const (
	PhaseFetch       = "fetch"
	PhaseFastForward = "fast-forward"
	PhasePush        = "push"
	PhaseCommit      = "commit"
	PhaseInit        = "init"
	PhaseHooks       = "hooks"
	PhaseRefresh     = "refresh"
)

// DefaultNetworkOpTimeout bounds individual remote Git fetch/push commands so a stalled
// network connection or unexpected auth prompt never hangs a batch operation indefinitely.
const DefaultNetworkOpTimeout = 60 * time.Second

// BatchEvent carries structured real-time progress for multi-repository CLI operations.
type BatchEvent struct {
	Kind      BatchEventKind
	Phase     string
	Total     int
	RepoPath  string
	Operation string
	Status    string // succeeded, failed, skipped, blocked
	Detail    string
	Duration  time.Duration
	Highlight bool // true emits a persistent streaming line above the transient progress bar
}

// BatchObserver receives real-time BatchEvent updates from batch operations.
// Implementations must be concurrency-safe.
type BatchObserver func(BatchEvent)

// EmitBatchEvent safely invokes obs when non-nil.
func EmitBatchEvent(obs BatchObserver, ev BatchEvent) {
	if obs != nil {
		obs(ev)
	}
}
