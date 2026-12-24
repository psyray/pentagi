package providers

import (
	"context"
	"strings"
	"unicode/utf8"
)

const (
	// enricherMinQuestionLength keeps trivial questions from paying for a full
	// enricher chain: below this the adviser answers directly.
	enricherMinQuestionLength = 80
	// enricherSubtaskLimit bounds the explicit enrichment of one subtask.
	enricherSubtaskLimit = 2
	// enricherFlowLimit bounds the explicit enrichment of the whole flow.
	enricherFlowLimit = 6
)

type harnessAdviceContextKey struct{}

// withHarnessAdvice marks a consultation initiated by the harness (planner,
// mentor, completion critic, progress watchdog). Harness consultations never
// run the enricher: they are part of the control loop and call the adviser
// directly.
func withHarnessAdvice(ctx context.Context) context.Context {
	return context.WithValue(ctx, harnessAdviceContextKey{}, true)
}

func isHarnessAdvice(ctx context.Context) bool {
	marked, _ := ctx.Value(harnessAdviceContextKey{}).(bool)

	return marked
}

// allowEnricher charges one explicit enrichment against the per-subtask and
// per-flow caps. It refuses a question too short to need enrichment and any
// call past either cap. The per-subtask count lives in the unified subtask
// ledger (when attached); the per-flow count stays scoped to the flow provider.
func (fp *flowProvider) allowEnricher(ctx context.Context, subtaskID *int64, question string) bool {
	if utf8.RuneCountInString(strings.TrimSpace(question)) < enricherMinQuestionLength {
		return false
	}

	fp.enricherMx.Lock()
	defer fp.enricherMx.Unlock()

	if fp.enricherFlowCount >= enricherFlowLimit {
		return false
	}
	if subtaskID != nil {
		if ledger := SubtaskLedgerFromContext(ctx); ledger != nil && !ledger.AllowEnricher(enricherSubtaskLimit) {
			return false
		}
	}
	fp.enricherFlowCount++

	return true
}
