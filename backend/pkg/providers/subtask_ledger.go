package providers

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	ledgerpkg "pentagi/pkg/ledger"
)

const (
	// subtaskHardCapFactor caps the total wall-clock of a subtask at this many
	// multiples of its planned window, even when it keeps making progress.
	subtaskHardCapFactor = 6
	// defaultSubtaskBudgetFallbackSeconds is the fallback when a subtask carries no
	// budget_seconds: a missing optional field must not disable the budget.
	defaultSubtaskBudgetFallbackSeconds = 600

	subtaskStateVersion = 1

	// Grace window after a no-progress window expires: the agent is asked to
	// close and the in-flight tool call is never cut before this delay.
	subtaskGracePercent = 15
	subtaskGraceMin     = 30 * time.Second
	subtaskGraceMax     = 5 * time.Minute
)

var subtaskTypeBudgetSeconds = map[string]int{
	"setup":                  300,
	"recon":                  300,
	"reconnaissance":         300,
	"enumeration":            600,
	"scanning":               600,
	"analysis":               600,
	"vulnerability-analysis": 900,
	"exploitation":           900,
	"coding":                 900,
	"verification":           300,
	"reporting":              300,
}

func defaultSubtaskBudgetSeconds(subtaskType string) int {
	if seconds, ok := subtaskTypeBudgetSeconds[subtaskType]; ok {
		return seconds
	}

	return defaultSubtaskBudgetFallbackSeconds
}

// subtaskGraceForWindow returns the grace delay allowed after the no-progress
// window expires: 15 % of the window, clamped between 30 s and 5 min. Very
// small windows (unit tests) get no grace so expiry stays immediate.
func subtaskGraceForWindow(window time.Duration) time.Duration {
	if window < time.Second {
		return 0
	}

	grace := window * subtaskGracePercent / 100
	if grace < subtaskGraceMin {
		grace = subtaskGraceMin
	}
	if grace > subtaskGraceMax {
		grace = subtaskGraceMax
	}

	return grace
}

// SubtaskJobSnapshot is the ledger view of one background job owned by the
// subtask. The tools registry owns execution; the ledger keeps the decision
// state (running, finished, expired, abandoned).
type SubtaskJobSnapshot struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind"`
	Command    string        `json:"command,omitempty"`
	OutputFile string        `json:"output_file,omitempty"`
	TTL        time.Duration `json:"ttl_ns,omitempty"`
	StartedAt  time.Time     `json:"started_at,omitempty"`
	FinishedAt time.Time     `json:"finished_at,omitempty"`
	Finished   bool          `json:"finished"`
	Succeeded  bool          `json:"succeeded"`
	Expired    bool          `json:"expired,omitempty"`
	State      string        `json:"state,omitempty"`
}

// SubtaskSnapshot is the versioned, JSON-friendly persisted state of one
// subtask. It is the single persisted source of truth for budget/progress,
// closure, observer, overrun, enricher count, unblocks, dead ends, jobs and
// usage accounting.
type SubtaskSnapshot struct {
	Version           int                   `json:"version"`
	Enabled           bool                  `json:"enabled"`
	Window            time.Duration         `json:"window_ns"`
	Grace             time.Duration         `json:"grace_ns"`
	HardDeadline      time.Time             `json:"hard_deadline"`
	Started           time.Time             `json:"started"`
	LastProgress      time.Time             `json:"last_progress"`
	LastFingerprint   string                `json:"last_fingerprint,omitempty"`
	ProgressSignals   int                   `json:"progress_signals"`
	ProgressClasses   []string              `json:"progress_classes,omitempty"`
	ProgressArtifacts []string              `json:"progress_artifacts,omitempty"`
	Calls             int                   `json:"calls"`
	Workers           map[string]int        `json:"workers,omitempty"`
	Meta              int                   `json:"meta"`
	TokensIn          int64                 `json:"tokens_in,omitempty"`
	TokensOut         int64                 `json:"tokens_out,omitempty"`
	CacheRead         int64                 `json:"cache_read,omitempty"`
	CacheWrite        int64                 `json:"cache_write,omitempty"`
	CostInput         float64               `json:"cost_input,omitempty"`
	CostOutput        float64               `json:"cost_output,omitempty"`
	Closure           closureState          `json:"closure"`
	Observer          progressObserverState `json:"observer"`
	OverrunStart      time.Time             `json:"overrun_start,omitempty"`
	OverrunRecorded   bool                  `json:"overrun_recorded,omitempty"`
	Enricher          int                   `json:"enricher,omitempty"`
	Unblocks          string                `json:"unblocks,omitempty"`
	DeadEnds          []string              `json:"dead_ends,omitempty"`
	Jobs              []SubtaskJobSnapshot  `json:"jobs,omitempty"`
	BudgetExpired     bool                  `json:"budget_expired,omitempty"`
}

// SubtaskLedger is the shared budget and progress registry of one subtask. It
// is created once per subtask (carried by the context) and owns the unified
// per-subtask state: window/grace/hard deadlines, deterministic progress,
// closure, observer, overrun, enricher count, unblocks, dead ends, jobs and
// usage accounting.
type SubtaskLedger struct {
	mu sync.Mutex

	enabled    bool
	window     time.Duration
	grace      time.Duration
	hardWindow time.Duration

	started      time.Time
	lastProgress time.Time
	hardDeadline time.Time

	lastFingerprint   string
	progressSignals   int
	progressClasses   []string
	progressArtifacts []string

	calls   int
	workers map[string]int
	meta    int
	usage   ledgerpkg.Usage

	closure  closureState
	observer *progressWatchdog

	overrunStart    time.Time
	overrunRecorded bool

	enricher      int
	unblocks      string
	deadEnds      []string
	jobs          []SubtaskJobSnapshot
	budgetExpired bool

	now func() time.Time
}

func newSubtaskLedger(window time.Duration, hardCapFactor int) *SubtaskLedger {
	return newSubtaskLedgerAt(window, hardCapFactor, time.Now())
}

func newSubtaskLedgerAt(window time.Duration, hardCapFactor int, start time.Time) *SubtaskLedger {
	if hardCapFactor <= 0 {
		hardCapFactor = subtaskHardCapFactor
	}
	grace := subtaskGraceForWindow(window)

	return &SubtaskLedger{
		enabled:      window > 0,
		window:       window,
		grace:        grace,
		hardWindow:   window * time.Duration(hardCapFactor),
		started:      start,
		lastProgress: start,
		hardDeadline: start.Add(window * time.Duration(hardCapFactor)),
		workers:      make(map[string]int),
		now:          time.Now,
	}
}

// newSubtaskLedgerForSubtask builds a ledger for a subtask. State is always
// tracked; enabled controls whether the budget window is enforced.
func newSubtaskLedgerForSubtask(window time.Duration, hardCapFactor int, enabled bool, start time.Time, now func() time.Time) *SubtaskLedger {
	ledger := newSubtaskLedgerAt(window, hardCapFactor, start)
	ledger.enabled = enabled && window > 0
	if now != nil {
		ledger.now = now
	}

	return ledger
}

// newSubtaskLedgerFromSnapshot restores the unified state of a subtask.
func newSubtaskLedgerFromSnapshot(snapshot SubtaskSnapshot, now func() time.Time) *SubtaskLedger {
	if now == nil {
		now = time.Now
	}

	ledger := &SubtaskLedger{
		enabled:           snapshot.Enabled,
		window:            snapshot.Window,
		grace:             snapshot.Grace,
		hardWindow:        snapshot.Window * subtaskHardCapFactor,
		started:           snapshot.Started,
		lastProgress:      snapshot.LastProgress,
		hardDeadline:      snapshot.HardDeadline,
		lastFingerprint:   snapshot.LastFingerprint,
		progressSignals:   snapshot.ProgressSignals,
		progressClasses:   append([]string(nil), snapshot.ProgressClasses...),
		progressArtifacts: append([]string(nil), snapshot.ProgressArtifacts...),
		calls:             snapshot.Calls,
		workers:           make(map[string]int, len(snapshot.Workers)),
		meta:              snapshot.Meta,
		usage: ledgerpkg.Usage{
			Input:      snapshot.TokensIn,
			Output:     snapshot.TokensOut,
			CacheRead:  snapshot.CacheRead,
			CacheWrite: snapshot.CacheWrite,
			CostInput:  snapshot.CostInput,
			CostOutput: snapshot.CostOutput,
		},
		closure:         snapshot.Closure,
		overrunStart:    snapshot.OverrunStart,
		overrunRecorded: snapshot.OverrunRecorded,
		enricher:        snapshot.Enricher,
		unblocks:        snapshot.Unblocks,
		deadEnds:        append([]string(nil), snapshot.DeadEnds...),
		jobs:            append([]SubtaskJobSnapshot(nil), snapshot.Jobs...),
		budgetExpired:   snapshot.BudgetExpired,
		now:             now,
	}
	for name, count := range snapshot.Workers {
		ledger.workers[name] = count
	}
	if ledger.grace == 0 && ledger.window >= time.Second {
		ledger.grace = subtaskGraceForWindow(ledger.window)
	}
	if snapshot.Observer.Enabled {
		ledger.observer = newProgressWatchdogFromState(snapshot.Observer)
	}

	return ledger
}

func (l *SubtaskLedger) nowTime() time.Time {
	if l != nil && l.now != nil {
		return l.now()
	}

	return time.Now()
}

func (l *SubtaskLedger) Enabled() bool {
	if l == nil {
		return false
	}

	return l.enabled
}

func (l *SubtaskLedger) Window() time.Duration {
	if l == nil {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.window
}

// ExpiredAt keeps the historical meaning: the no-progress window is exhausted
// (or the hard cap is reached).
func (l *SubtaskLedger) ExpiredAt(now time.Time) bool {
	return l.WindowExpiredAt(now) || l.HardExpiredAt(now)
}

func (l *SubtaskLedger) Expired() bool {
	return l.ExpiredAt(l.nowTime())
}

func (l *SubtaskLedger) WindowExpiredAt(now time.Time) bool {
	if l == nil || !l.enabled {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return now.After(l.lastProgress.Add(l.window))
}

// RearmWindow restarts the progress window from now without touching the hard
// cap or a recorded budget expiry. A persisted subtask that resumes after a
// pause (for example waiting for operator input) would otherwise expire on its
// very first call because lastProgress is stale.
func (l *SubtaskLedger) RearmWindow(now time.Time) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.budgetExpired {
		return
	}
	if !l.hardDeadline.IsZero() && now.After(l.hardDeadline) {
		return
	}
	l.lastProgress = now
}

func (l *SubtaskLedger) HardExpiredAt(now time.Time) bool {
	if l == nil || !l.enabled {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return !l.hardDeadline.IsZero() && now.After(l.hardDeadline)
}

func (l *SubtaskLedger) Deadline() time.Time {
	if l == nil {
		return time.Time{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.lastProgress.Add(l.window)
}

func (l *SubtaskLedger) GraceDeadline() time.Time {
	if l == nil {
		return time.Time{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.lastProgress.Add(l.window).Add(l.grace)
}

func (l *SubtaskLedger) GraceElapsedAt(now time.Time) bool {
	if l == nil || !l.enabled {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.hardDeadline.IsZero() && now.After(l.hardDeadline) {
		return true
	}

	return now.After(l.lastProgress.Add(l.window).Add(l.grace))
}

func (l *SubtaskLedger) GraceElapsed() bool {
	return l.GraceElapsedAt(l.nowTime())
}

func (l *SubtaskLedger) HardDeadline() time.Time {
	if l == nil {
		return time.Time{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.hardDeadline
}

// ObserveToolResult re-arms the no-progress window when a tool output is a new
// deterministic signal (new output fingerprint). Repeated identical output
// does not count as progress.
func (l *SubtaskLedger) ObserveToolResult(toolName, result string) bool {
	return l.observeToolResultAt(toolName, result, l.nowTime())
}

func (l *SubtaskLedger) observeToolResultAt(toolName, result string, now time.Time) bool {
	progress, _ := l.observeToolCallAt(toolName, nil, result, now)

	return progress
}

// ObserveToolCall classifies one tool call with args and result using the
// deterministic progress signal rules (evidence, artifact, credential, output;
// meta tools are ignored) and re-arms the window on a new fingerprint.
func (l *SubtaskLedger) ObserveToolCall(toolName string, args json.RawMessage, result string) (bool, subtaskProgressSignal) {
	return l.observeToolCallAt(toolName, args, result, l.nowTime())
}

func (l *SubtaskLedger) observeToolCallAt(toolName string, args json.RawMessage, result string, now time.Time) (bool, subtaskProgressSignal) {
	if l == nil {
		return false, subtaskProgressSignal{}
	}
	signal, ok := toolProgressSignal(toolName, args, result)
	if !ok || signal.Fingerprint == "" {
		return false, subtaskProgressSignal{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if signal.Fingerprint == l.lastFingerprint {
		return false, signal
	}
	l.lastFingerprint = signal.Fingerprint
	l.lastProgress = now
	l.progressSignals++
	if signal.Class != "" {
		l.progressClasses = appendUniqueString(l.progressClasses, signal.Class)
	}
	for _, path := range signal.Paths {
		l.progressArtifacts = appendUniqueString(l.progressArtifacts, path)
	}

	return true, signal
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}

	return append(values, value)
}

func (l *SubtaskLedger) RecordCall(worker string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls++
	if l.workers == nil {
		l.workers = make(map[string]int)
	}
	l.workers[worker]++
}

func (l *SubtaskLedger) RecordMeta() {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.meta++
}

func (l *SubtaskLedger) RecordUsage(usage ledgerpkg.Usage) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.usage.Input += usage.Input
	l.usage.Output += usage.Output
	l.usage.CacheRead += usage.CacheRead
	l.usage.CacheWrite += usage.CacheWrite
	l.usage.CostInput += usage.CostInput
	l.usage.CostOutput += usage.CostOutput
}

func (l *SubtaskLedger) ProgressSignals() int {
	if l == nil {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.progressSignals
}

func (l *SubtaskLedger) Calls() int {
	if l == nil {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.calls
}

func (l *SubtaskLedger) Workers() map[string]int {
	if l == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	workers := make(map[string]int, len(l.workers))
	for name, count := range l.workers {
		workers[name] = count
	}

	return workers
}

func (l *SubtaskLedger) Meta() int {
	if l == nil {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.meta
}

// ClosureState returns the persisted closure verification state.
func (l *SubtaskLedger) ClosureState() closureState {
	if l == nil {
		return closureState{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.closure
}

func (l *SubtaskLedger) SaveClosureState(state closureState) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.closure = state
}

// Observer returns the live progress observer of the subtask, or nil.
func (l *SubtaskLedger) Observer() *progressWatchdog {
	if l == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.observer
}

func (l *SubtaskLedger) SetObserver(observer *progressWatchdog) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.observer = observer
}

// Started returns the time the subtask execution actually started, or zero
// when it is unknown.
func (l *SubtaskLedger) Started() time.Time {
	if l == nil {
		return time.Time{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.started
}

// OverrunStart returns the recorded overrun anchor, or zero when none yet.
func (l *SubtaskLedger) OverrunStart() time.Time {
	if l == nil {
		return time.Time{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.overrunStart
}

func (l *SubtaskLedger) SetOverrunStart(start time.Time) {
	if l == nil || start.IsZero() {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.overrunStart.IsZero() || start.Before(l.overrunStart) {
		l.overrunStart = start
	}
}

func (l *SubtaskLedger) OverrunRecorded() bool {
	if l == nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.overrunRecorded
}

// MarkOverrunRecorded reports whether this call recorded the subtask overrun
// for the first time.
func (l *SubtaskLedger) MarkOverrunRecorded() bool {
	if l == nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.overrunRecorded {
		return false
	}
	l.overrunRecorded = true

	return true
}

// AllowEnricher charges one enrichment against the per-subtask limit.
func (l *SubtaskLedger) AllowEnricher(limit int) bool {
	if l == nil {
		return true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if limit > 0 && l.enricher >= limit {
		return false
	}
	l.enricher++

	return true
}

func (l *SubtaskLedger) EnricherCount() int {
	if l == nil {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.enricher
}

func (l *SubtaskLedger) Unblocks() string {
	if l == nil {
		return ""
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.unblocks
}

func (l *SubtaskLedger) SetUnblocks(unblocks string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.unblocks = unblocks
}

func (l *SubtaskLedger) AddDeadEnd(title string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if strings.TrimSpace(title) == "" {
		return
	}
	l.deadEnds = appendUniqueString(l.deadEnds, title)
}

func (l *SubtaskLedger) DeadEnds() []string {
	if l == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.deadEnds...)
}

func (l *SubtaskLedger) SetJobs(jobs []SubtaskJobSnapshot) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.jobs = append([]SubtaskJobSnapshot(nil), jobs...)
}

func (l *SubtaskLedger) Jobs() []SubtaskJobSnapshot {
	if l == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]SubtaskJobSnapshot(nil), l.jobs...)
}

func (l *SubtaskLedger) BudgetExpired() bool {
	if l == nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.budgetExpired
}

// MarkBudgetExpired reports whether this call recorded the budget expiry for
// the first time.
func (l *SubtaskLedger) MarkBudgetExpired() bool {
	if l == nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.budgetExpired {
		return false
	}
	l.budgetExpired = true

	return true
}

// Snapshot returns an immutable, JSON-friendly copy of the unified state.
func (l *SubtaskLedger) Snapshot() SubtaskSnapshot {
	if l == nil {
		return SubtaskSnapshot{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	snapshot := SubtaskSnapshot{
		Version:           subtaskStateVersion,
		Enabled:           l.enabled,
		Window:            l.window,
		Grace:             l.grace,
		HardDeadline:      l.hardDeadline,
		Started:           l.started,
		LastProgress:      l.lastProgress,
		LastFingerprint:   l.lastFingerprint,
		ProgressSignals:   l.progressSignals,
		ProgressClasses:   append([]string(nil), l.progressClasses...),
		ProgressArtifacts: append([]string(nil), l.progressArtifacts...),
		Calls:             l.calls,
		Workers:           make(map[string]int, len(l.workers)),
		Meta:              l.meta,
		TokensIn:          l.usage.Input,
		TokensOut:         l.usage.Output,
		CacheRead:         l.usage.CacheRead,
		CacheWrite:        l.usage.CacheWrite,
		CostInput:         l.usage.CostInput,
		CostOutput:        l.usage.CostOutput,
		Closure:           l.closure,
		OverrunStart:      l.overrunStart,
		OverrunRecorded:   l.overrunRecorded,
		Enricher:          l.enricher,
		Unblocks:          l.unblocks,
		DeadEnds:          append([]string(nil), l.deadEnds...),
		Jobs:              append([]SubtaskJobSnapshot(nil), l.jobs...),
		BudgetExpired:     l.budgetExpired,
	}
	for name, count := range l.workers {
		snapshot.Workers[name] = count
	}
	if l.observer != nil {
		snapshot.Observer = l.observer.snapshotState()
	}

	return snapshot
}

type subtaskLedgerContextKey struct{}

func withSubtaskLedger(ctx context.Context, ledger *SubtaskLedger) context.Context {
	if ledger == nil {
		return ctx
	}

	return context.WithValue(ctx, subtaskLedgerContextKey{}, ledger)
}

// SubtaskLedgerFromContext returns the shared ledger of the running subtask, or
// nil when the chain runs outside a budgeted subtask.
func SubtaskLedgerFromContext(ctx context.Context) *SubtaskLedger {
	ledger, _ := ctx.Value(subtaskLedgerContextKey{}).(*SubtaskLedger)

	return ledger
}

// ledgerExpiryPollInterval is how often a nested delegation re-checks the shared
// subtask ledger while its agent call is in flight.
const ledgerExpiryPollInterval = time.Second

// ledgerDelegationInterruptedResponse is the tool result handed back to a parent
// when the shared subtask budget window expired while a delegated agent was
// still running. It is a normal result, not an error: the parent regains control
// and closes the subtask gracefully on its next iteration.
const ledgerDelegationInterruptedResponse = "Delegation interrupted: the subtask budget window expired without new progress. " +
	"Summarize what was found so far and close this subtask, or state in one sentence why the objective is blocked."

// withLedgerExpiry derives a context cancelled when the shared subtask ledger's
// grace window has elapsed (or its hard cap is reached), so a nested delegation
// cannot outlive the parent's budget. The window expiry itself only asks the
// chain to close; the grace period lets the in-flight tool call finish.
func withLedgerExpiry(parent context.Context, ledger *SubtaskLedger) (context.Context, context.CancelFunc) {
	if ledger == nil || !ledger.Enabled() {
		return parent, func() {}
	}

	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(ledgerExpiryPollInterval)
		defer ticker.Stop()
		for {
			if ledger.GraceElapsed() {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	return ctx, func() {
		cancel()
		<-done
	}
}
