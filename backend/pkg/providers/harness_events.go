package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
)

const harnessEventInsertTimeout = 3 * time.Second

const (
	harnessEventChainStart         = "chain_start"
	harnessEventClosureVerdict     = "closure_verdict"
	harnessEventClosureCritic      = "closure_critic"
	harnessEventClosureAccepted    = "closure_accepted"
	harnessEventClosureForced      = "closure_forced"
	harnessEventAdviserConsult     = "adviser_consult"
	harnessEventObserverNudge      = "observer_nudge"
	harnessEventObserverAdvisory   = "observer_advisory"
	harnessEventCapabilityHint     = "capability_hint"
	harnessEventSubtaskOverrun     = "subtask_overrun"
	harnessEventDeadEnd            = "dead_end"
	harnessEventBackgroundJobStart = "background_job_start"
	harnessEventBackgroundJobDone  = "background_job_done"

	harnessEventLedgerSnapshot = "ledger_snapshot"
	harnessEventBudgetExpired  = "budget_expired"
	harnessEventProgressSignal = "progress_signal"
	harnessEventRefinerPatch   = "refiner_patch"
)

// harnessEventSink is the narrow database contract of the harness
// instrumentation. database.Querier satisfies it in production; unit tests can
// leave it nil (the recording is a no-op) or plug a fake.
type harnessEventSink interface {
	CreateHarnessEvent(ctx context.Context, arg database.CreateHarnessEventParams) (database.HarnessEvent, error)
}

type agentChainDepthKey struct{}

func withAgentChainDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, agentChainDepthKey{}, depth)
}

func agentChainDepth(ctx context.Context) int {
	if depth, ok := ctx.Value(agentChainDepthKey{}).(int); ok {
		return depth
	}

	return 0
}

// recordHarnessEvent persists one control-loop decision (closure verdict,
// critic outcome, observer escalation, adviser consultation, chain start) so the
// harness stays measurable after the container logs are gone. Failures are
// logged and swallowed: an instrumentation write must never break a chain.
func (fp *flowProvider) recordHarnessEvent(
	ctx context.Context,
	taskID, subtaskID *int64,
	chainID int64,
	agentType, eventType string,
	detail map[string]any,
) {
	if fp == nil || fp.harnessEvents == nil || fp.flowID <= 0 {
		return
	}
	if detail == nil {
		detail = map[string]any{}
	}
	payload, err := json.Marshal(detail)
	if err != nil {
		logrus.WithContext(ctx).WithError(err).WithField("event_type", eventType).
			Warn("failed to marshal harness event detail")
		payload = []byte("{}")
	}

	chain := sql.NullInt64{}
	if chainID > 0 {
		chain = sql.NullInt64{Int64: chainID, Valid: true}
	}

	insertCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), harnessEventInsertTimeout)
	defer cancel()

	if _, err := fp.harnessEvents.CreateHarnessEvent(insertCtx, database.CreateHarnessEventParams{
		FlowID:    fp.flowID,
		TaskID:    database.Int64ToNullInt64(taskID),
		SubtaskID: database.Int64ToNullInt64(subtaskID),
		ChainID:   chain,
		AgentType: agentType,
		EventType: eventType,
		Detail:    payload,
	}); err != nil {
		logrus.WithContext(ctx).WithError(err).WithField("event_type", eventType).
			Warn("failed to persist harness event")
	}
}

func adviserVerdictName(verdict adviserVerdict) string {
	switch verdict {
	case adviserVerdictPlan:
		return "plan"
	case adviserVerdictExec:
		return "exec"
	case adviserVerdictClose:
		return "close"
	case adviserVerdictAbort:
		return "abort"
	default:
		return "unknown"
	}
}

// observeClosureVerdict records an adviser verdict on the closure detector and
// persists the resulting state transition (PLAN/EXEC reset, CLOSE/ABORT
// increment). Keeping the observation and the event together guarantees the
// event reflects the counters the detector actually used.
func (fp *flowProvider) observeClosureVerdict(
	ctx context.Context,
	cd *closureDetector,
	taskID, subtaskID *int64,
	chainID int64,
	agentType, source, answer string,
) {
	if cd == nil {
		return
	}

	verdict := parseAdviserVerdict(answer)
	cd.observeVerdict(answer)

	fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, agentType, harnessEventClosureVerdict, map[string]any{
		"source":           source,
		"verdict":          adviserVerdictName(verdict),
		"close_signals":    cd.closeSignals,
		"abort_signals":    cd.abortSignals,
		"idle_calls":       cd.idleCalls,
		"critic_confirmed": cd.criticConfirmed,
		"critic_calls":     cd.criticCalls,
	})
}

// maxRefinerPatchErrorRunes bounds the error text copied into a refiner_patch
// harness event so a long model reply cannot bloat the row.
const maxRefinerPatchErrorRunes = 400

// refinerPatchRejectReason classifies a refiner patch refusal into a small set
// of failure modes for aggregation. The coding/setup limit is checked before
// the generic operation bound because its message also says "maximum is".
func refinerPatchRejectReason(err error) string {
	if err == nil {
		return "ok"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "must state in unblocks"):
		return "unblocks_missing"
	case strings.Contains(msg, "coding/setup"):
		return "coding_adds_limit"
	case strings.Contains(msg, "credential-access/cracking subtasks"):
		return "credential_adds_limit"
	case strings.Contains(msg, "new subtasks per refinement round"):
		return "adds_limit"
	case strings.Contains(msg, "maximum is"):
		return "operations_limit"
	case strings.Contains(msg, "requires at least one field"):
		return "empty_modify"
	default:
		return "invalid_patch"
	}
}

// refinerPatchDetail builds the detail payload of one refiner_patch harness
// event: whether the patch was accepted, why it was refused, the patch shape
// and how the credential-access/cracking operations stated their unblocks.
// unblocks_present is true when at least one credential operation carries a
// value; unblocks_missing counts the ones that do not.
func refinerPatchDetail(patch tools.SubtaskPatch, accepted bool, reason string, err error) map[string]any {
	_, withUnblocks, missing := patch.CredentialOperationStats()
	detail := map[string]any{
		"accepted":         accepted,
		"reason":           reason,
		"operations":       len(patch.Operations),
		"credential_adds":  patch.CredentialAddCount(),
		"unblocks_present": withUnblocks > 0,
		"unblocks_missing": missing,
	}
	if err != nil {
		detail["error"] = truncateRefinerPatchError(err.Error())
	}

	return detail
}

func truncateRefinerPatchError(msg string) string {
	if utf8.RuneCountInString(msg) <= maxRefinerPatchErrorRunes {
		return msg
	}

	return string([]rune(msg)[:maxRefinerPatchErrorRunes]) + "..."
}
