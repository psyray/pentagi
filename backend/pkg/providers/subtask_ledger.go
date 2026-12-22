package providers

import (
	"context"
	"strings"
	"sync"
	"time"
)

const (
	// subtaskHardCapFactor caps the total wall-clock of a subtask at this many
	// multiples of its planned window, even when it keeps making progress.
	subtaskHardCapFactor = 6
	// defaultSubtaskBudgetFallbackSeconds is the fallback when a subtask carries no
	// budget_seconds: a missing optional field must not disable the budget.
	defaultSubtaskBudgetFallbackSeconds = 600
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

// SubtaskLedger is the shared budget and progress registry of one subtask. It
// is created once per subtask and carried by the context through every nested
// delegation, so N delegations cannot multiply the subtask window.
//
// The budget is a budget without progress: reaching the window expires the
// subtask only when no new deterministic progress signal was observed inside
// the window. The hard deadline bounds the total run even when it progresses.
type SubtaskLedger struct {
	mu sync.Mutex

	enabled    bool
	window     time.Duration
	hardWindow time.Duration

	started      time.Time
	lastProgress time.Time
	hardDeadline time.Time

	lastFingerprint string
	progressSignals int

	calls   int
	workers map[string]int
	meta    int
}

func newSubtaskLedger(window time.Duration, hardCapFactor int) *SubtaskLedger {
	return newSubtaskLedgerAt(window, hardCapFactor, time.Now())
}

func newSubtaskLedgerAt(window time.Duration, hardCapFactor int, now time.Time) *SubtaskLedger {
	if hardCapFactor <= 0 {
		hardCapFactor = subtaskHardCapFactor
	}

	return &SubtaskLedger{
		enabled:      window > 0,
		window:       window,
		hardWindow:   window * time.Duration(hardCapFactor),
		started:      now,
		lastProgress: now,
		hardDeadline: now.Add(window * time.Duration(hardCapFactor)),
		workers:      make(map[string]int),
	}
}

func (l *SubtaskLedger) Enabled() bool {
	if l == nil {
		return false
	}

	return l.enabled
}

// Expired reports whether the subtask reached its no-progress window or its
// absolute hard cap.
func (l *SubtaskLedger) Expired() bool {
	return l.ExpiredAt(time.Now())
}

func (l *SubtaskLedger) ExpiredAt(now time.Time) bool {
	if l == nil || !l.enabled {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.hardDeadline.IsZero() && now.After(l.hardDeadline) {
		return true
	}

	return now.After(l.lastProgress.Add(l.window))
}

func (l *SubtaskLedger) Deadline() time.Time {
	if l == nil {
		return time.Time{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.lastProgress.Add(l.window)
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
	return l.observeToolResultAt(toolName, result, time.Now())
}

func (l *SubtaskLedger) observeToolResultAt(toolName, result string, now time.Time) bool {
	if l == nil || !l.enabled {
		return false
	}

	fingerprint := outputFingerprint(toolName + "\x00" + result)
	if fingerprint == "" {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if fingerprint == l.lastFingerprint {
		return false
	}
	l.lastFingerprint = fingerprint
	l.lastProgress = now
	l.progressSignals++

	return true
}

func (l *SubtaskLedger) RecordCall(worker string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls++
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

// withSubtaskLedger attaches a new ledger to ctx for the subtask, when the
// budget is enabled and the subtask type is covered.
// ledgerExpiryPollInterval is how often a nested delegation re-checks the shared
// subtask ledger while its agent call is in flight.
const ledgerExpiryPollInterval = time.Second

// ledgerDelegationInterruptedResponse is the tool result handed back to a parent
// when the shared subtask budget window expired while a delegated agent was
// still running. It is a normal result, not an error: the parent regains control
// and closes the subtask gracefully on its next iteration.
const ledgerDelegationInterruptedResponse = "Delegation interrupted: the subtask budget window expired without new progress. " +
	"Summarize what was found so far and close this subtask, or state in one sentence why the objective is blocked."

// withLedgerExpiry derives a context cancelled when the shared subtask ledger
// expires (no progress within its window or its hard cap) so a nested delegation
// cannot outlive the parent's budget. The returned stop function cancels the
// watcher and must be called when the derived operation returns. A nil or
// disabled ledger returns the parent context unchanged.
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
			if ledger.Expired() {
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

func (fp *flowProvider) withSubtaskLedger(ctx context.Context, subtaskID *int64) context.Context {
	if SubtaskLedgerFromContext(ctx) != nil || !fp.subtaskBudgetEnabled || subtaskID == nil || fp.db == nil {
		return ctx
	}

	subtask, err := fp.db.GetSubtask(ctx, *subtaskID)
	if err != nil {
		return ctx
	}

	subtaskType := ""
	if subtask.Type.Valid {
		subtaskType = subtask.Type.String
	}
	if !subtaskBudgetTypeAllowed(fp.subtaskBudgetTypes, subtaskType) {
		return ctx
	}

	budgetSeconds := defaultSubtaskBudgetSeconds(strings.ToLower(strings.TrimSpace(subtaskType)))
	if subtask.BudgetSeconds.Valid && subtask.BudgetSeconds.Int32 > 0 {
		budgetSeconds = int(subtask.BudgetSeconds.Int32)
	}
	window := subtaskBudgetWindow(budgetSeconds, subtaskBudgetFactorForType(fp.subtaskBudgetFactor, subtaskType))
	if window <= 0 {
		return ctx
	}

	return withSubtaskLedger(ctx, newSubtaskLedger(window, subtaskHardCapFactor))
}
