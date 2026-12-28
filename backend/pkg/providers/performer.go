package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"pentagi/pkg/cast"
	"pentagi/pkg/csum"
	"pentagi/pkg/database"
	"pentagi/pkg/graphiti"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/observability/langfuse"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/templates"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
	"github.com/vxcontrol/langchaingo/llms"
	"github.com/vxcontrol/langchaingo/llms/reasoning"
	"github.com/vxcontrol/langchaingo/llms/streaming"
)

const (
	maxRetriesToCallSimpleChain = 3
	maxRetriesToCallAgentChain  = 3
	maxRetriesToCallFunction    = 3
	// repeatEchoLimit caps the previous tool answer quoted back on a repeat, so
	// echoing it cannot re-inflate a chain that is already being summarized.
	repeatEchoLimit                = 4096
	maxReflectorCallsPerChain      = 3
	maxGeneralAgentChainIterations = 100
	maxLimitedAgentChainIterations = 20
	maxAgentShutdownIterations     = 3
	maxSoftDetectionsBeforeAbort   = 4
	delayBetweenRetries            = 5 * time.Second
	// toolStepStoreTimeout bounds the write of a tool step, which outlives a stop of the run.
	toolStepStoreTimeout = 10 * time.Second
)

// ErrAgentModelCall marks failures while obtaining a usable model response.
// Persistence and tool execution errors deliberately do not carry this marker:
// callers may fall back from an optional model step only when the saved plan is
// still trustworthy.
var ErrAgentModelCall = errors.New("agent model call failed")

type callResult struct {
	streamID  int64
	funcCalls []llms.ToolCall
	info      map[string]any
	thinking  *reasoning.ContentReasoning
	content   string
}

// fillCallResult folds one LLM response into result: text parts are joined into
// content, reasoning is captured for logging, tool call arguments are sanitized
// (invalid JSON is replaced with an empty object so the tool-call fixer can
// regenerate them later). A response with neither text nor tool calls is an
// error so the caller can retry.
func (fp *flowProvider) fillCallResult(result *callResult, resp *llms.ContentResponse, logger *logrus.Entry) error {
	var stopReason string
	var parts []string

	if resp == nil || len(resp.Choices) == 0 {
		return fmt.Errorf("no choices in response")
	}

	for _, choice := range resp.Choices {
		if stopReason == "" {
			stopReason = choice.StopReason
		}

		if choice.GenerationInfo != nil {
			result.info = choice.GenerationInfo
		}

		// Extract reasoning for logging/analytics (provider-aware)
		if result.thinking.IsEmpty() {
			if !choice.Reasoning.IsEmpty() {
				result.thinking = choice.Reasoning
			} else if len(choice.ToolCalls) > 0 && !choice.ToolCalls[0].Reasoning.IsEmpty() {
				// Gemini puts reasoning in first tool call when tools are used
				result.thinking = choice.ToolCalls[0].Reasoning
			}
		}

		if strings.TrimSpace(choice.Content) != "" {
			parts = append(parts, choice.Content)
		}

		for _, toolCall := range choice.ToolCalls {
			if toolCall.FunctionCall == nil {
				continue
			}
			sanitizedArgs := cast.SanitizeJSONControlChars(toolCall.FunctionCall.Arguments)
			if !json.Valid([]byte(sanitizedArgs)) {
				logger.WithFields(logrus.Fields{
					"tool_call_id": toolCall.ID,
					"tool_name":    toolCall.FunctionCall.Name,
					"raw_args":     toolCall.FunctionCall.Arguments[:min(200, len(toolCall.FunctionCall.Arguments))],
				}).Warn("tool call has invalid JSON arguments, replacing with empty object to allow tool-call fixer to regenerate them")
				sanitizedArgs = "{}"
			}
			toolCall.FunctionCall.Arguments = sanitizedArgs
			result.funcCalls = append(result.funcCalls, toolCall)
		}
	}

	result.content = strings.Join(parts, "\n")
	if strings.Trim(result.content, "' \"\n\r\t") == "" && len(result.funcCalls) == 0 {
		return fmt.Errorf("no content and tool calls in response: stop reason '%s'", stopReason)
	}

	return nil
}

// subtaskBudgetWindow returns the time window a subtask-bound chain may run,
// computed from the planned budget and a factor. Zero means no window.
func subtaskBudgetWindow(budgetSeconds, factor int) time.Duration {
	if budgetSeconds <= 0 {
		return 0
	}
	if factor <= 0 {
		factor = 3
	}

	return time.Duration(budgetSeconds*factor) * time.Second
}

// subtaskBudgetFactorForType keeps coding deliverables bounded even when the
// global factor is generous: a coding subtask gets budget_seconds once, not
// multiplied. Other types keep the configured factor.
func subtaskBudgetFactorForType(factor int, subtaskType string) int {
	if strings.EqualFold(strings.TrimSpace(subtaskType), "coding") {
		return 1
	}

	return factor
}

// subtaskBudgetTypeAllowed reports whether subtaskType is in the comma-separated
// allow list. "*" allows every type; an empty list allows none (fail-safe).
func subtaskBudgetTypeAllowed(types, subtaskType string) bool {
	types = strings.TrimSpace(types)
	if types == "*" {
		return true
	}
	if types == "" {
		return false
	}

	want := strings.ToLower(strings.TrimSpace(subtaskType))
	for _, t := range strings.Split(types, ",") {
		if strings.ToLower(strings.TrimSpace(t)) == want {
			return true
		}
	}

	return false
}

// subtaskBudgetDeadline returns the deadline for a subtask-bound chain, or the
// zero time when the enforcement is disabled, the subtask type is not listed, or
// the subtask has no planned budget. The deadline is computed from the chain
// start, so each delegation gets its own window (soft bound, graceful shutdown).
func (fp *flowProvider) subtaskBudgetDeadline(ctx context.Context, subtaskID *int64) time.Time {
	if !fp.subtaskBudgetEnabled || subtaskID == nil || fp.db == nil {
		return time.Time{}
	}

	subtask, err := fp.db.GetSubtask(ctx, *subtaskID)
	if err != nil {
		return time.Time{}
	}

	subtaskType := ""
	if subtask.Type.Valid {
		subtaskType = subtask.Type.String
	}
	if !subtaskBudgetTypeAllowed(fp.subtaskBudgetTypes, subtaskType) {
		return time.Time{}
	}
	if !subtask.BudgetSeconds.Valid || subtask.BudgetSeconds.Int32 <= 0 {
		return time.Time{}
	}

	window := subtaskBudgetWindow(int(subtask.BudgetSeconds.Int32), subtaskBudgetFactorForType(fp.subtaskBudgetFactor, subtaskType))
	if window <= 0 {
		return time.Time{}
	}

	return time.Now().Add(window)
}

func (fp *flowProvider) performAgentChain(
	ctx context.Context,
	optAgentType pconfig.ProviderOptionsType,
	chainID int64,
	taskID, subtaskID *int64,
	chain []llms.MessageContent,
	executor tools.ContextToolsExecutor,
	summarizer csum.Summarizer,
) error {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.flowProvider.performAgentChain")
	defer span.End()

	chainDepth := agentChainDepth(ctx)
	ctx = withAgentChainDepth(ctx, chainDepth+1)
	ctx = fp.withFlowLedger(ctx)
	if SubtaskLedgerFromContext(ctx) == nil && subtaskID != nil {
		ctx = fp.withSubtaskLedger(ctx, subtaskID)
	}

	var (
		wantToStop        bool
		monitor           = fp.buildMonitor()
		detector          = &repeatingDetector{}
		failureDet        = &failureDetector{} // no-progress / repeated-output detector (compteur d'échecs par primitive)
		summarizerHandler = fp.GetSummarizeResultHandler(taskID, subtaskID)
	)

	var toolSchemas []llms.Tool
	if executor != nil {
		toolSchemas = executor.Tools()
	}
	summarizer = fp.summarizerFor(optAgentType, chain, toolSchemas, summarizer)

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(fp.flowID, taskID, subtaskID, logrus.Fields{
		"provider":     fp.Type(),
		"agent":        optAgentType,
		"msg_chain_id": chainID,
	}))

	lastUpdateTime := time.Now()
	rollLastUpdateTime := func() float64 {
		durationDelta := time.Since(lastUpdateTime).Seconds()
		lastUpdateTime = time.Now()
		return durationDelta
	}

	executionContext, err := fp.getExecutionContext(ctx, taskID, subtaskID)
	if err != nil {
		logger.WithError(err).Error("failed to get execution context")
		return fmt.Errorf("failed to get execution context: %w", err)
	}

	groupID := fp.cfg.GroupID(fp.flowID)
	toolTypeMapping := tools.GetToolTypeMapping()

	var maxCallsLimit int
	switch optAgentType {
	case pconfig.OptionsTypeAssistant, pconfig.OptionsTypePrimaryAgent,
		pconfig.OptionsTypePentester, pconfig.OptionsTypeCoder, pconfig.OptionsTypeInstaller:
		if fp.maxGACallsLimit <= 0 {
			maxCallsLimit = maxGeneralAgentChainIterations
		} else {
			maxCallsLimit = max(fp.maxGACallsLimit, maxAgentShutdownIterations*2)
		}
	default:
		if fp.maxLACallsLimit <= 0 {
			maxCallsLimit = maxLimitedAgentChainIterations
		} else {
			maxCallsLimit = max(fp.maxLACallsLimit, maxAgentShutdownIterations*2)
		}
	}

	fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventChainStart, map[string]any{
		"depth":     chainDepth,
		"max_calls": maxCallsLimit,
	})

	// Closure enforcement: a subtask-bound chain honours the subtask tool-call
	// budget, and every chain honours the adviser close verdicts. Both force the
	// graceful shutdown phase instead of relying on the model to obey advisory text.
	closureDet := &closureDetector{
		enabled:        fp.closureEnabled,
		closeThreshold: fp.adviserCloseLimit,
		minIdleCalls:   fp.closeVerifyMinIdle,
		criticEnabled:  fp.closeVerifyCritic,
		abortLimit:     fp.adviserAbortLimit,
	}
	ledger := SubtaskLedgerFromContext(ctx)
	if ledger != nil {
		closureDet.restoreState(ledger.ClosureState())
		closureDet.onChange = func(state closureState) { ledger.SaveClosureState(state) }
	}

	watchdog := fp.newProgressWatchdogForAgent(ctx, optAgentType, taskID, subtaskID)
	if watchdog != nil {
		// The observer is shared per subtask; the call cap is per chain, and a
		// nested chain restores its parent's cap when it returns.
		previousCallCap := watchdog.callCap
		watchdog.callCap = maxCallsLimit
		defer func() { watchdog.callCap = previousCallCap }()
	}

	// Overrun is measured for every subtask type, independently of the
	// enforcement allowlist, and reported once as a metric (never a hard cut).
	plannedOverrunSeconds := fp.plannedSubtaskBudgetSeconds(ctx, subtaskID)
	fp.observeSubtaskOverrun(ctx, taskID, subtaskID, chainID, string(optAgentType), plannedOverrunSeconds)
	// Also evaluate the overrun when the chain returns (barrier, error or
	// completion) so wall clock accumulated inside the last iteration is seen.
	defer func() {
		fp.observeSubtaskOverrun(ctx, taskID, subtaskID, chainID, string(optAgentType), plannedOverrunSeconds)
	}()

	forcedRecorded := map[string]bool{}
	recordForced := func(reason string, detail map[string]any) {
		if forcedRecorded[reason] {
			return
		}
		forcedRecorded[reason] = true
		if detail == nil {
			detail = map[string]any{}
		}
		detail["reason"] = reason
		fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventClosureForced, detail)
	}

	for iteration := 0; ; iteration++ {
		if ledger != nil {
			ledger.RecordCall(string(optAgentType))
			// Project the flow's background jobs owned by this subtask into the
			// ledger so the persisted state shows running, expired and done jobs.
			fp.syncSubtaskJobs(ledger, taskID, subtaskID, false)
		}
		fp.observeSubtaskOverrun(ctx, taskID, subtaskID, chainID, string(optAgentType), plannedOverrunSeconds)
		if iteration >= maxCallsLimit {
			msg := fmt.Sprintf("agent chain exceeded maximum iterations (%d)", maxCallsLimit)
			logger.WithField("iteration", iteration).Error(msg)
			return fmt.Errorf("%w: %s", ErrAgentModelCall, msg)
		}

		// Operator steer: messages sent while the chain is working are handed to
		// the model at the next turn. They never cancel the call already running;
		// the operator uses the interrupt mode or Stop for that.
		if steers := drainSteer(ctx); len(steers) > 0 {
			for _, steer := range steers {
				chain = append(chain, llms.TextParts(llms.ChatMessageTypeHuman, operatorSteerPrefix+steer))
				if _, err := fp.putMsgLog(ctx, database.MsglogTypeInput, taskID, subtaskID, 0, "steer", steer); err != nil {
					logger.WithError(err).Warn("failed to record delivered operator steer")
				}
			}
			if err := fp.updateMsgChain(ctx, optAgentType, chainID, chain, rollLastUpdateTime()); err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to update msg chain with operator steer")
				return err
			}
			logger.WithField("count", len(steers)).Info("operator steer delivered to agent chain")
		}

		// Background jobs (detached cracking tools and long scans) report back
		// here: each finished result is injected once into the chain that owns the
		// job, so the agent reads it without polling the output file.
		if reports := fp.collectBackgroundJobReports(taskID, subtaskID); len(reports) > 0 {
			for _, report := range reports {
				chain = append(chain, llms.TextParts(llms.ChatMessageTypeHuman, backgroundJobReportMessage(report)))
				detail := backgroundJobDoneDetail(report)
				detail["agent"] = string(optAgentType)
				// The event belongs to the job owner, not to the chain that
				// happened to drain it.
				fp.recordHarnessEvent(ctx, report.TaskID, report.SubtaskID, chainID, string(optAgentType),
					harnessEventBackgroundJobDone, detail)
			}
			if err := fp.updateMsgChain(ctx, optAgentType, chainID, chain, rollLastUpdateTime()); err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to update msg chain with background job results")
				return err
			}
			logger.WithField("count", len(reports)).Info("background job results delivered to agent chain")
		}

		// Stage 2: a close signal that survived the deterministic idle gate is only
		// honoured if an independent completion critic confirms the objective is
		// genuinely met. A rejected signal is fed back and the chain keeps working.
		if closureDet.evaluate() == closureVerify {
			closeSignals := closureDet.closeSignals
			if evidence, ok := solidEvidenceFromChain(chain); ok {
				closureDet.confirm()
				logger.WithFields(logrus.Fields{
					"iteration":      iteration,
					"evidence_class": evidence.Class,
					"close_signals":  closureDet.closeSignals,
				}).Info("closure accepted on structured evidence without critic")
				fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventClosureAccepted, map[string]any{
					"source":         "evidence",
					"evidence_class": evidence.Class,
					"iteration":      iteration,
					"close_signals":  closeSignals,
				})
			} else {
				criticStartedAt := time.Now()
				confirmed, reason := fp.performCompletionCritic(ctx, optAgentType, chainID, taskID, subtaskID, chain, executor)
				criticDetail := map[string]any{
					"iteration":     iteration,
					"close_signals": closeSignals,
					"duration_ms":   time.Since(criticStartedAt).Milliseconds(),
				}
				if confirmed {
					closureDet.confirm()
					logger.WithFields(logrus.Fields{"iteration": iteration, "close_signals": closureDet.closeSignals}).
						Warn("completion critic confirmed closure, invoking reflector for graceful termination")
					criticDetail["outcome"] = "confirmed"
					criticDetail["critic_calls"] = closureDet.criticCalls
					fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventClosureCritic, criticDetail)
					fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventClosureAccepted, map[string]any{
						"source":        "critic",
						"iteration":     iteration,
						"close_signals": closeSignals,
					})
				} else {
					closureDet.rejectWithReason(reason)
					chain = append(chain, closureRejectionMessage(reason))
					logger.WithFields(logrus.Fields{"iteration": iteration, "reason": reason}).
						Warn("completion critic rejected the close signal, the subtask keeps working")
					criticDetail["outcome"] = "rejected"
					criticDetail["reason"] = reason
					criticDetail["critic_calls"] = closureDet.criticCalls
					fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventClosureCritic, criticDetail)
				}
			}
		}

		decision := closureDet.evaluate()
		abortForced := decision == closureAbort
		closureForced := decision == closureForce
		deadEndForced := watchdog != nil && watchdog.consumeDeadEndPending()
		budgetForced := false
		budgetReason := ""
		if ledger != nil && ledger.Enabled() {
			now := time.Now()
			switch {
			case ledger.HardExpiredAt(now):
				budgetForced = true
				budgetReason = "hard"
			case ledger.WindowExpiredAt(now):
				budgetForced = true
				budgetReason = "window"
			}
		}
		var result *callResult
		if abortForced || budgetForced || deadEndForced || closureForced || iteration >= maxCallsLimit-maxAgentShutdownIterations {
			if abortForced {
				logger.WithFields(logrus.Fields{
					"iteration":     iteration,
					"abort_signals": closureDet.abortSignals,
					"abort_limit":   closureDet.abortLimit,
				}).Warn("progress watchdog abort verdict reached, invoking reflector for a blocked shutdown")
				recordForced("abort", map[string]any{
					"iteration":     iteration,
					"abort_signals": closureDet.abortSignals,
					"abort_limit":   closureDet.abortLimit,
					"close_signals": closureDet.closeSignals,
				})

				result = &callResult{
					content: "The progress watchdog adviser has declared this subtask impossible or self-contradictory as written. " +
						"Stop now, preserve the evidence, and close this subtask as blocked, stating the contradiction in one sentence.",
				}
			} else if budgetForced {
				budgetEnd := time.Time{}
				if ledger != nil {
					budgetEnd = ledger.Deadline()
					if ledger.MarkBudgetExpired() {
						fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventBudgetExpired, map[string]any{
							"reason":           budgetReason,
							"window_seconds":   int(ledger.Window().Seconds()),
							"grace_deadline":   ledger.GraceDeadline().Format(time.RFC3339),
							"hard_deadline":    ledger.HardDeadline().Format(time.RFC3339),
							"calls":            ledger.Calls(),
							"progress_signals": ledger.ProgressSignals(),
						})
					}
				}
				logger.WithFields(logrus.Fields{
					"iteration":  iteration,
					"budget_end": budgetEnd.Format(time.RFC3339),
					"reason":     budgetReason,
				}).Warn("subtask budget exceeded without progress, invoking reflector for graceful termination")
				recordForced("budget", map[string]any{
					"iteration":  iteration,
					"budget_end": budgetEnd.Format(time.RFC3339),
					"reason":     budgetReason,
				})

				result = &callResult{
					content: "I can’t continue this multi-turn chain because I’ve reached the planned time budget for this subtask. " +
						"Summarize what was accomplished and close the subtask now.",
				}
			} else if deadEndForced {
				logger.WithFields(logrus.Fields{
					"iteration":   iteration,
					"calls_total": watchdog.callsTotal,
					"nudges":      watchdog.nudges,
					"advisories":  watchdog.advisories,
					"extensions":  watchdog.extensions,
					"reason":      watchdog.lastTriggerReason,
				}).Warn("progress watchdog declared a dead end, invoking reflector for a graceful blocked closure")
				recordForced("dead_end", map[string]any{
					"iteration":   iteration,
					"calls_total": watchdog.callsTotal,
					"nudges":      watchdog.nudges,
					"advisories":  watchdog.advisories,
					"extensions":  watchdog.extensions,
					"reason":      watchdog.lastTriggerReason,
				})

				result = &callResult{
					content: "The progress watchdog has declared a dead end: no progress after the nudge and advisory budget. " +
						"Stop now, preserve the evidence, and close this subtask as blocked, stating the dead end in one sentence.",
				}
			} else {
				if closureForced {
					logger.WithFields(logrus.Fields{
						"iteration":     iteration,
						"close_signals": closureDet.closeSignals,
					}).Warn("closure enforcement reached, invoking reflector for graceful termination")
					recordForced("close", map[string]any{
						"iteration":     iteration,
						"close_signals": closureDet.closeSignals,
						"critic_calls":  closureDet.criticCalls,
					})
				} else {
					logger.WithFields(logrus.Fields{
						"iteration": iteration,
						"limit":     maxCallsLimit,
					}).Warn("max tool calls limit will be reached soon, invoking reflector for graceful termination")
					recordForced("max_calls", map[string]any{
						"iteration": iteration,
						"limit":     maxCallsLimit,
					})
				}

				result = &callResult{
					content: fmt.Sprintf(
						"I can’t continue this multi-turn chain because I’m too close to the AI agent iteration limit (%d).",
						maxCallsLimit,
					),
				}
			}
		} else {
			if summarizer != nil {
				if compacted, done := compactChainForWindowWithBeta(
					ctx, fp, optAgentType, chain, toolSchemas, summarizerHandler, fp.tcIDTemplate, summarizerBeta(fp.cfg),
				); done {
					chain = compacted
					if err := fp.updateMsgChain(ctx, optAgentType, chainID, chain, rollLastUpdateTime()); err != nil {
						obs.LogErrorOrCancel(logger, err, "failed to update msg chain")
						return err
					}
				}
			}

			result, err = fp.callWithRetries(ctx, optAgentType, chainID, taskID, subtaskID, chain, executor, executionContext, iteration)
			if err != nil && provider.IsContextOverflowError(err) {
				if compacted, done := fp.forceCompactChain(ctx, optAgentType, chain, toolSchemas, summarizerHandler); done {
					chain = compacted
					if uerr := fp.updateMsgChain(ctx, optAgentType, chainID, chain, rollLastUpdateTime()); uerr != nil {
						obs.LogErrorOrCancel(logger, uerr, "failed to update msg chain")
						return uerr
					}
					result, err = fp.callWithRetries(ctx, optAgentType, chainID, taskID, subtaskID, chain, executor, executionContext, iteration)
				}
			}
			if err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to call agent chain")
				return err
			}

			if err := fp.updateMsgChainUsage(ctx, chainID, optAgentType, result.info, rollLastUpdateTime()); err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to update msg chain usage")
				return err
			}
		}

		if len(result.funcCalls) == 0 {
			if optAgentType == pconfig.OptionsTypeAssistant {
				fp.storeAgentResponseToGraphiti(ctx, groupID, optAgentType, result, taskID, subtaskID, chainID)
				return fp.processAssistantResult(ctx, logger, chainID, chain, result, summarizer, summarizerHandler, rollLastUpdateTime())
			} else {
				// Build AI message with reasoning for reflector (universal pattern)
				reflectorMsg := llms.MessageContent{Role: llms.ChatMessageTypeAI}
				if part, ok := aiResponsePart(result.content, result.thinking); ok {
					reflectorMsg.Parts = append(reflectorMsg.Parts, part)
				}
				result, err = fp.performReflector(
					ctx, optAgentType, chainID, taskID, subtaskID,
					append(chain, reflectorMsg), executor,
					fp.getLastHumanMessage(chain), result.content, executionContext, 1)
				if err != nil {
					fields := logrus.Fields{}
					if result != nil {
						fields["content"] = result.content[:min(1000, len(result.content))]
						if !result.thinking.IsEmpty() {
							fields["thinking"] = result.thinking.Content[:min(1000, len(result.thinking.Content))]
						}
						fields["execution"] = executionContext[:min(1000, len(executionContext))]
					}
					obs.LogErrorOrCancel(logger.WithFields(fields), err, "failed to perform reflector")
					return err
				}
			}
		}

		fp.storeAgentResponseToGraphiti(ctx, groupID, optAgentType, result, taskID, subtaskID, chainID)

		msg := llms.MessageContent{Role: llms.ChatMessageTypeAI}
		// Universal pattern: preserve content with or without reasoning (works for all providers thanks to deduplication)
		if part, ok := aiResponsePart(result.content, result.thinking); ok {
			msg.Parts = append(msg.Parts, part)
		}
		for _, toolCall := range result.funcCalls {
			msg.Parts = append(msg.Parts, toolCall)
		}
		chain = append(chain, msg)

		if err := fp.updateMsgChain(ctx, optAgentType, chainID, chain, rollLastUpdateTime()); err != nil {
			obs.LogErrorOrCancel(logger, err, "failed to update msg chain")
			return err
		}

		// On a context the run's cancellation cannot reach: a call that ran has
		// spent its time and what it returned is real, and a stop that landed
		// while it ran must not take either out of the conversation. Bounded, so
		// a stopped run cannot hang on it.
		storeToolStep := func() error {
			storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), toolStepStoreTimeout)
			defer cancel()

			return fp.updateMsgChain(storeCtx, optAgentType, chainID, chain, rollLastUpdateTime())
		}

		for idx, toolCall := range result.funcCalls {
			if toolCall.FunctionCall == nil {
				continue
			}

			funcName := toolCall.FunctionCall.Name
			response, err := fp.execToolCall(
				ctx, optAgentType, chainID, idx, result, monitor, detector, failureDet, closureDet, watchdog, executor, taskID, subtaskID, chain,
			)

			if err == nil && ledger != nil {
				if progressed, signal := ledger.ObserveToolCall(funcName, json.RawMessage(toolCall.FunctionCall.Arguments), response); progressed {
					fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventProgressSignal, map[string]any{
						"tool":        funcName,
						"kind":        signal.Kind,
						"class":       signal.Class,
						"paths":       signal.Paths,
						"sha256":      signal.SHA256,
						"fingerprint": signal.Fingerprint[:min(16, len(signal.Fingerprint))],
					})
				}
			}

			if err == nil {
				// Visibility only: note the listener ports and results files a
				// tool references so the scheduler and capacity preflight can
				// see the flow's claimed resources.
				recordFlowClaims(ctx, taskID, subtaskID, funcName, json.RawMessage(toolCall.FunctionCall.Arguments), response)
			}

			if toolTypeMapping[funcName] != tools.AgentToolType {
				fp.storeToolExecutionToGraphiti(
					ctx, groupID, optAgentType, toolCall, response, err, executor, taskID, subtaskID, chainID,
				)
			}

			if err != nil {
				obs.LogErrorOrCancel(logger.WithFields(logrus.Fields{
					"func_name": funcName,
					"func_args": toolCall.FunctionCall.Arguments,
				}), err, "failed to exec tool call")
				// Nothing is appended for a call that left no result, so this
				// write carries only the seconds the call ran.
				if storeErr := storeToolStep(); storeErr != nil {
					obs.LogErrorOrCancel(logger, storeErr, "failed to record the time of the tool call")
				}
				return err
			}
			fp.flowBoard().Observe(funcName, response)

			chain = append(chain, llms.MessageContent{
				Role: llms.ChatMessageTypeTool,
				Parts: []llms.ContentPart{
					llms.ToolCallResponse{
						ToolCallID: toolCall.ID,
						Name:       funcName,
						Content:    response,
					},
				},
			})
			if err := storeToolStep(); err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to update msg chain")
				return err
			}

			if executor.IsBarrierFunction(funcName) {
				wantToStop = true
			}
		}

		if wantToStop {
			return nil
		}

		if summarizer != nil {
			// it returns the same chain state if error occurs
			chain, err = summarizer.SummarizeChain(ctx, summarizerHandler, chain, fp.tcIDTemplate)
			if err != nil {
				// log swallowed error
				_, observation := obs.Observer.NewObservation(ctx)
				observation.Event(
					langfuse.WithEventName("chain summarization error swallowed"),
					langfuse.WithEventInput(chain),
					langfuse.WithEventStatus(err.Error()),
					langfuse.WithEventLevel(langfuse.ObservationLevelWarning),
					langfuse.WithEventMetadata(langfuse.Metadata{
						"tc_id_template": fp.tcIDTemplate,
						"msg_chain_id":   chainID,
						"error":          err.Error(),
					}),
				)
				logger.WithError(err).Warn("failed to summarize chain")
			} else if err := fp.updateMsgChain(ctx, optAgentType, chainID, chain, rollLastUpdateTime()); err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to update msg chain")
				return err
			}
		}
	}
}

func (fp *flowProvider) execToolCall(
	ctx context.Context,
	optAgentType pconfig.ProviderOptionsType,
	chainID int64,
	toolCallIDx int,
	result *callResult,
	monitor *executionMonitor,
	detector *repeatingDetector,
	failureDet *failureDetector,
	closureDet *closureDetector,
	watchdog *progressWatchdog,
	executor tools.ContextToolsExecutor,
	taskID, subtaskID *int64,
	chain []llms.MessageContent,
) (string, error) {
	var (
		streamID int64
		thinking string
	)

	// use streamID and thinking only for first tool call to minimize content
	if toolCallIDx == 0 {
		streamID = result.streamID
		if !result.thinking.IsEmpty() {
			thinking = result.thinking.Content
		}
	}

	toolCall := result.funcCalls[toolCallIDx]
	if toolCall.FunctionCall == nil {
		return "", fmt.Errorf("tool call function call is nil")
	}

	funcName := toolCall.FunctionCall.Name
	funcArgs := json.RawMessage(toolCall.FunctionCall.Arguments)

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(fp.flowID, taskID, subtaskID, logrus.Fields{
		"agent":        fp.Type(),
		"func_name":    funcName,
		"func_args":    string(funcArgs)[:min(1000, len(funcArgs))],
		"tool_call_id": toolCall.ID,
		"msg_chain_id": chainID,
	}))

	// P4.17: once the watchdog declared a dead end on this subtask, stop the
	// orchestrator from delegating again on the same subtask. It can still call
	// advice, done or hack_result to close the subtask cleanly.
	if watchdog != nil && watchdog.deadEndSealed && isDelegationToolName(funcName) {
		refusal := "The progress watchdog has sealed this subtask as a dead end: do not delegate again on the same subtask. " +
			"Close the subtask as blocked, or let the planner propose a genuinely new hypothesis in a new subtask."
		watchdog.markDeadEndPending()
		logger.WithField("delegation_tool", funcName).Warn("delegation refused: the subtask is sealed as a dead end")

		return refusal, nil
	}

	if detector.detect(toolCall) {
		if len(detector.funcCalls) >= RepeatingToolCallThreshold+maxSoftDetectionsBeforeAbort {
			errMsg := fmt.Sprintf("tool '%s' repeated %d times consecutively, aborting chain", funcName, len(detector.funcCalls))
			logger.WithField("repeat_count", len(detector.funcCalls)).Error(errMsg)
			return "", errors.New(errMsg)
		}

		response := repeatingToolResponse(funcName, len(detector.funcCalls), detector.lastResponse)

		_, observation := obs.Observer.NewObservation(ctx)
		observation.Event(
			langfuse.WithEventName("repeating tool call detected"),
			langfuse.WithEventInput(funcArgs),
			langfuse.WithEventMetadata(map[string]any{
				"tool_call_id": toolCall.ID,
				"tool_name":    funcName,
				"msg_chain_id": chainID,
			}),
			langfuse.WithEventStatus("failed"),
			langfuse.WithEventLevel(langfuse.ObservationLevelError),
			langfuse.WithEventOutput(response),
		)
		logger.Warn("failed to exec function: tool call is repeating")

		return response, nil
	}

	var (
		err      error
		response string
	)

	// A nested agent delegation (pentester, coder, searcher, advice, ...) runs a
	// full child chain inside this tool call. Watch the shared subtask ledger so
	// the parent's budget expiry interrupts the child instead of blocking the
	// parent until the child finishes on its own.
	delegationLedger := SubtaskLedgerFromContext(ctx)
	watchedDelegation := tools.GetToolType(funcName) == tools.AgentToolType &&
		delegationLedger != nil && delegationLedger.Enabled()

	for idx := 0; idx <= maxRetriesToCallFunction; idx++ {
		if idx == maxRetriesToCallFunction {
			err = fmt.Errorf("reached max retries to call function: %w", err)
			obs.LogErrorOrCancel(logger, err, "failed to exec function")
			return "", fmt.Errorf("failed to exec function '%s': %w", funcName, err)
		}

		// Keep the caller, the final error and the retry warnings aligned with the
		// arguments actually sent on this attempt, not the original tool call.
		toolCall.FunctionCall.Arguments = string(funcArgs)
		logger = logger.WithField("func_args", string(funcArgs)[:min(1000, len(funcArgs))])

		execCtx, stopDelegationWatch := ctx, func() {}
		if watchedDelegation {
			execCtx, stopDelegationWatch = withLedgerExpiry(ctx, delegationLedger)
		}
		response, err = executor.Execute(execCtx, streamID, toolCall.ID, funcName, funcName, thinking, funcArgs)
		stopDelegationWatch()
		if err != nil {
			if watchedDelegation && ctx.Err() == nil && delegationLedger.Expired() &&
				(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				logger.WithError(err).Warn("delegation interrupted: the subtask budget window expired without progress")
				detector.lastResponse = ledgerDelegationInterruptedResponse
				return ledgerDelegationInterruptedResponse, nil
			}
			if errors.Is(err, context.Canceled) {
				return "", err
			}

			if errors.Is(err, tools.ErrRecoverable) {
				// The tool rejected a well-formed call for a reason the agent can
				// change (unknown identifier, invalid enum value, too many files...).
				// Feed the message back as the tool result so the next iteration can
				// correct itself, instead of asking the JSON corrector to rewrite the
				// same arguments and aborting the chain when it cannot.
				logger.WithError(err).Warn("tool returned a recoverable error, feeding it back to the agent")
				response = err.Error()
				detector.lastResponse = response
				err = nil
				break
			}

			if errors.Is(err, tools.ErrFlowStateGuard) {
				// Not an argument-format problem: the flow/task/subtask is in a state
				// that makes this call impossible right now (task running, no plan
				// yet, stale subtask, ...). Retrying fixToolCallArgs can't change
				// that, so surface it to the agent immediately instead of burning
				// retries on "corrected" arguments that won't help.
				logger.WithError(err).Warn("the flow state refused the call; handing the reason to the agent")
				refusal := fmt.Sprintf("The `%s` call did not run: %s", funcName, err.Error())
				detector.lastResponse = refusal
				return refusal, nil
			}

			logger.WithError(err).Warn("failed to exec function")

			funcExecErr := err
			funcSchema, err := executor.GetToolSchema(funcName)
			if err != nil {
				logger.WithError(err).Error("failed to get tool schema")
				return "", fmt.Errorf("failed to get tool schema: %w", err)
			}

			funcArgs, err = fp.fixToolCallArgs(ctx, funcName, funcArgs, funcSchema, funcExecErr)
			if err != nil {
				obs.LogErrorOrCancel(logger, err, "failed to fix tool call args")
				return "", correctorFailure(ctx, err, funcName, funcExecErr)
			}
			logger.WithField("corrected_args", string(funcArgs)[:min(1000, len(funcArgs))]).
				Debug("tool call arguments corrected")
		} else {
			detector.lastResponse = response
			break
		}
	}

	// Capture the raw tool output before directives or watchdog commentary may
	// augment it; both the no-progress fingerprint and the closure idle check
	// must see the primitive's own output.
	rawResponse := response
	if funcName == tools.TerminalToolName {
		if started, ok := parseBackgroundJobStarted(rawResponse); ok {
			fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType),
				harnessEventBackgroundJobStart, map[string]any{
					"id":          started.id,
					"kind":        started.kind,
					"output_file": started.output,
					"ttl":         started.ttl,
					"agent":       string(optAgentType),
				})
		}
	}
	closureDet.observeResult(rawResponse)
	if watchdog != nil {
		watchdog.observeResult(funcName, rawResponse)
		// P4.1: classify the raw output (structured evidence/credential plus new
		// target facts) so only real proof re-arms the progress window.
		signal, _ := toolProgressSignal(funcName, funcArgs, rawResponse)
		// P4.22: only a call that actually acted on a declared target may
		// contribute target facts; web search and local reads never do.
		signal.TargetFacing = toolTouchesTarget(funcName, funcArgs, watchdog.targets)
		watchdog.observeEvidence(signal, rawResponse)
		// P4.22: when a fresh credential or session evidence is observed, inject
		// the one-shot session-capability reminder right after the tool result.
		if hint := watchdog.consumeCapabilityHint(); hint != "" {
			response = formatWatchdogResponse(response, hint)
			logger.WithFields(logrus.Fields{
				"calls_total":    watchdog.callsTotal,
				"evidence_total": watchdog.evidenceTotal,
			}).Warn("session capability hint injected")
			fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventCapabilityHint, map[string]any{
				"calls_total":    watchdog.callsTotal,
				"evidence_total": watchdog.evidenceTotal,
			})
		}
	}

	// An explicit adviser consultation is a close signal source too. Without
	// this, a `Verdict: CLOSE` returned to the agent's own `advice` call was
	// silently ignored by the closure detector.
	if funcName == tools.AdviceToolName {
		fp.observeClosureVerdict(ctx, closureDet, taskID, subtaskID, chainID, string(optAgentType), "advice", rawResponse)
	}

	// No-progress / repeated-failure detection (compteur d'echecs par primitive).
	// Keys on the tool RESULT, not the call identity: catches the case where the
	// agent keeps calling the same primitive with different args that all return
	// the same dead-end output (flow 24: terminal returning FILEERROR=1 for every
	// PJL FSDOWNLOAD variant). Mirrors repeatingDetector soft->abort pattern.
	if triggered, count := failureDet.detect(funcName, rawResponse); triggered {
		if failureDet.directivesInjected >= maxDirectivesBeforeAbort {
			errMsg := fmt.Sprintf("primitive '%s' still producing identical output after %d pivot directives (no progress), aborting chain - pivot to a different approach", funcName, failureDet.directivesInjected)
			logger.WithFields(logrus.Fields{"repeat_count": count, "directives": failureDet.directivesInjected}).Error(errMsg)
			return "", errors.New(errMsg)
		}
		directive := fmt.Sprintf("\n\n[!] PRIMITIVE '%s' has produced the same output %d times in a row (no progress / likely a dead-end). You are in a CONFIRMED rabbit hole on this primitive. ABANDON it and pivot to a fundamentally different approach. Do NOT call '%s' again with the same intent - try a different tool, a different technique, or step back and reconsider the plan.", funcName, count, funcName)
		response = response + directive
		failureDet.directivesInjected++
		failureDet.softReset()
		logger.WithFields(logrus.Fields{"repeat_count": count, "directive_num": failureDet.directivesInjected}).Warn("no-progress detected, injected pivot directive")
	}

	if watchdog != nil {
		switch watchdog.observe(funcName, funcArgs, time.Now()) {
		case watchdogNudge:
			response = formatWatchdogResponse(response, watchdog.nudgeMessage(time.Now()))
			logger.WithFields(logrus.Fields{
				"calls_since_contact": watchdog.lastTriggerCalls,
				"nudges":              watchdog.nudges,
				"reason":              watchdog.lastTriggerReason,
				"targets":             watchdog.targets,
			}).Warn("progress watchdog nudge injected")
			fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventObserverNudge, map[string]any{
				"calls_since_contact":  watchdog.lastTriggerCalls,
				"calls_since_evidence": watchdog.callsSinceEvidence,
				"evidence_total":       watchdog.evidenceTotal,
				"calls_total":          watchdog.callsTotal,
				"nudges":               watchdog.nudges,
				"reason":               watchdog.lastTriggerReason,
			})
		case watchdogAdvisory:
			if watchdog.adviserEnabled && executor.IsFunctionExists(tools.AdviceToolName) {
				advice, err := fp.performWatchdogAdvisory(
					ctx, string(optAgentType), taskID, subtaskID, chain, executor, watchdog, time.Now(),
				)
				if err != nil {
					logger.WithError(err).Warn("progress watchdog adviser unavailable")
				} else {
					fp.observeClosureVerdict(ctx, closureDet, taskID, subtaskID, chainID, string(optAgentType), "watchdog", advice)
					verdict := parseAdviserVerdict(advice)
					rabbitHole := adviserSignalsRabbitHole(advice)
					if rabbitHole && verdict != adviserVerdictAbort {
						verdict = adviserVerdictAbort
					}
					extended := false
					if rabbitHole {
						// The adviser declares a rabbit hole / no new hypothesis: close the
						// subtask gracefully instead of granting another attempt (P4.2).
						watchdog.markDeadEndPending()
					} else if verdict == adviserVerdictPlan || verdict == adviserVerdictExec {
						extended = watchdog.grantExtension(verdict == adviserVerdictPlan)
						if extended {
							logger.WithField("extensions", watchdog.extensions).
								Info("progress watchdog adviser verdict grants a bounded extension")
						}
					}
					response = formatEnhancedToolResponse(response, advice)
					logger.WithFields(logrus.Fields{
						"advisories":    watchdog.advisories,
						"abort_signals": closureDet.abortSignals,
						"verdict":       verdict,
						"extension":     extended,
						"extensions":    watchdog.extensions,
					}).Warn("progress watchdog adviser consulted")
					fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventObserverAdvisory, map[string]any{
						"advisories":           watchdog.advisories,
						"calls_since_evidence": watchdog.callsSinceEvidence,
						"evidence_total":       watchdog.evidenceTotal,
						"calls_total":          watchdog.callsTotal,
						"reason":               watchdog.lastTriggerReason,
						"verdict":              adviserVerdictName(verdict),
						"extension":            extended,
						"extensions":           watchdog.extensions,
						"rabbit_hole":          rabbitHole,
					})
				}
			}
		case watchdogDeadEnd:
			response = formatWatchdogResponse(response, watchdog.deadEndMessage())
			watchdog.markDeadEndPending()
			logger.WithFields(logrus.Fields{
				"calls_total": watchdog.callsTotal,
				"nudges":      watchdog.nudges,
				"advisories":  watchdog.advisories,
				"extensions":  watchdog.extensions,
				"reason":      watchdog.lastTriggerReason,
			}).Warn("progress watchdog declared a dead end, the subtask chain will close gracefully")
			fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, string(optAgentType), harnessEventDeadEnd, map[string]any{
				"calls_total":          watchdog.callsTotal,
				"calls_since_evidence": watchdog.callsSinceEvidence,
				"evidence_total":       watchdog.evidenceTotal,
				"nudges":               watchdog.nudges,
				"advisories":           watchdog.advisories,
				"extensions":           watchdog.extensions,
				"reason":               watchdog.lastTriggerReason,
				"subtask_type":         watchdog.subtaskType,
				"title":                watchdog.title,
			})
		}
	}

	return response, nil
}

func (fp *flowProvider) callWithRetries(
	ctx context.Context,
	optAgentType pconfig.ProviderOptionsType,
	chainID int64,
	taskID, subtaskID *int64,
	chain []llms.MessageContent,
	executor tools.ContextToolsExecutor,
	executionContext string,
	iteration int,
) (*callResult, error) {
	var (
		err     error
		errs    []error
		msgType = database.MsglogTypeAnswer
		resp    *llms.ContentResponse
		result  callResult
	)

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(fp.flowID, taskID, subtaskID, logrus.Fields{
		"agent":        fp.Type(),
		"msg_chain_id": chainID,
		"agent_type":   optAgentType,
	}))

	ticker := time.NewTicker(delayBetweenRetries)
	defer ticker.Stop()

	// chainTrimmed guards the last-resort history truncation (context window) to one
	// pass per chain call; callAgent applies the learned max_tokens clamp, if any
	chainTrimmed := false
	callAgent := func(streamCb streaming.Callback) (*llms.ContentResponse, error) {
		options := make([]llms.CallOption, 0, 2)
		if isVerdictTemperatureZero(ctx) {
			options = append(options, llms.WithTemperature(0))
		}
		if knowledge, ok := fp.getContextWindowKnowledge(optAgentType); ok && knowledge.learned() {
			// dynamic per-call budget from the CURRENT chain size — the fresh-rejection
			// path re-learns exact numbers, this keeps every call inside the window
			// in between while giving back room when the summarizer shrinks the history
			maxTokens, usable := dynamicGenerationBudget(knowledge, estimateChainTokens(chain))
			if usable {
				logger.WithField("clamped_max_tokens", maxTokens).Info("calling agent chain with context-window-clamped max tokens")
				options = append(options, llms.WithMaxTokens(maxTokens))
			}
		}
		if len(options) > 0 {
			return fp.CallWithExtraOptions(ctx, optAgentType, chain, executor.Tools(), streamCb, options...)
		}
		return fp.CallWithTools(ctx, optAgentType, chain, executor.Tools(), streamCb)
	}

	fillResult := func(resp *llms.ContentResponse) error {
		return fp.fillCallResult(&result, resp, logger)
	}

	// CLM best-of-N: when enabled for this agent type and this chain iteration
	// (see clmVerifier.shouldRun), the first attempt of this chain call requests
	// N completions in a single request and lets the CLM verifier pick the one
	// to execute (the rest are only logged).
	clmActive := fp.clm.appliesTo(optAgentType) && fp.clm.shouldRun(iteration)
	clmFailed := false

	for idx := 0; idx <= maxRetriesToCallAgentChain; idx++ {
		if idx == maxRetriesToCallAgentChain {
			reflectorResult, err := fp.performCallerReflector(
				ctx, optAgentType, chainID, taskID, subtaskID, chain, executor, executionContext, errs,
			)
			if err != nil {
				msg := fmt.Sprintf("failed to call agent chain: max retries reached, %d", idx)
				// The final reflector failure determines whether fallback is safe.
				// Earlier model errors are context, not causes: joining them here
				// would make a later database failure look like a model refusal.
				return nil, fmt.Errorf("%s; prior attempts: %v: %w", msg, errors.Join(errs...), err)
			}

			return reflectorResult, nil
		}

		var streamCb streaming.Callback
		if fp.streamCb != nil {
			result.streamID = fp.callCounter.Add(1)
			streamCb = func(ctx context.Context, chunk streaming.Chunk) error {
				switch chunk.Type {
				case streaming.ChunkTypeReasoning:
					if chunk.Reasoning.IsEmpty() {
						return nil
					}
					return fp.streamCb(ctx, &StreamMessageChunk{
						Type:     StreamMessageChunkTypeThinking,
						MsgType:  msgType,
						Thinking: chunk.Reasoning,
						StreamID: result.streamID,
					})
				case streaming.ChunkTypeText:
					return fp.streamCb(ctx, &StreamMessageChunk{
						Type:     StreamMessageChunkTypeContent,
						MsgType:  msgType,
						Content:  chunk.Content,
						StreamID: result.streamID,
					})
				case streaming.ChunkTypeToolCall:
					// skip tool call chunks (we don't need them for now)
				case streaming.ChunkTypeDone:
					return fp.streamCb(ctx, &StreamMessageChunk{
						Type:     StreamMessageChunkTypeFlush,
						MsgType:  msgType,
						StreamID: result.streamID,
					})
				}
				return nil
			}
		}

		if clmActive && !clmFailed {
			// Streaming stays off here: N parallel choices would interleave into
			// one unreadable live stream; the winning completion is flushed to
			// the UI once after the loop instead.
			var nresp *llms.ContentResponse
			nresp, err = fp.CallWithExtraOptions(
				ctx, optAgentType, chain, executor.Tools(), nil, llms.WithN(fp.clm.bestOfN),
			)
			if err == nil && len(nresp.Choices) < fp.clm.bestOfN {
				// Some OpenAI-compatible backends silently ignore n (Ollama Cloud
				// via LiteLLM returns a single completion): gather the remaining
				// candidates with sequential plain calls so the verifier still has
				// a menu to rank. A smaller menu is fine, the rank runs on what
				// was collected; only the starved single-candidate case skips it.
				logger.WithFields(logrus.Fields{
					"requested": fp.clm.bestOfN,
					"returned":  len(nresp.Choices),
				}).Info("clm best-of-N: backend returned fewer completions than requested, gathering the rest sequentially")
				for len(nresp.Choices) < fp.clm.bestOfN {
					var eresp *llms.ContentResponse
					eresp, err = fp.CallWithExtraOptions(ctx, optAgentType, chain, executor.Tools(), nil)
					if err != nil || len(eresp.Choices) == 0 {
						logger.WithError(err).Warn("clm best-of-N: sequential candidate gathering failed, ranking whatever was collected")
						err = nil
						break
					}
					nresp.Choices = append(nresp.Choices, eresp.Choices[0])
				}
			}
			if err == nil {
				var chosen *callResult
				chosen, err = fp.chooseBestOfN(ctx, chain, optAgentType, nresp.Choices, logger)
				if err == nil {
					chosen.streamID = result.streamID
					result = *chosen
					break
				}
			}
			clmFailed = true
			logger.WithError(err).Warn("clm best-of-N attempt failed, falling back to plain completion for this chain call")
			err = nil
		}

		resp, err = callAgent(streamCb)
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrAgentModelCall, err)
		}
		// a context-window 400 is deliberately not fatal: contextWindowClamped /
		// contextWindowNeedsTrim below turn it into a clamp or chain trim + retry,
		// so only the remaining deterministic errors bail out here
		if isDeterministicError(err) && !isContextWindowExceededError(err) {
			return nil, fmt.Errorf("failed to call agent chain: %w", errors.Join(append(errs, err)...))
		}
		if err == nil {
			err = fillResult(resp)
			if err != nil {
				err = fmt.Errorf("%w: %w", ErrAgentModelCall, err)
			}
		}
		if err == nil {
			break
		} else {
			errs = append(errs, err)

			// Saying "will retry" for a call the loop is about to abandon is
			// what makes this line unreadable in a log. The wrapped ctx.Err() is
			// the same error the select below would return one statement later,
			// which matters: the provider replaces a cancellation with a bare
			// message of its own, and the controllers that unwind a stopped flow
			// test for context.Canceled with errors.Is.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("context canceled while waiting for retry: %w", ctxErr)
			}

			logger.WithFields(logrus.Fields{
				"retry_iteration": idx,
				"error":           err.Error()[:min(200, len(err.Error()))],
			}).Warn("agent chain call failed, will retry")
		}

		switch fp.handleContextWindowExceeded(optAgentType, err, logger) {
		case contextWindowClamped:
			// budget learned from the fresh error numbers — retry immediately
			continue
		case contextWindowNeedsTrim:
			if !chainTrimmed {
				if trimmed := trimChainForContextWindow(chain); len(trimmed) < len(chain) {
					chain = trimmed
					chainTrimmed = true
					logger.Warn("context window exceeded with no usable generation budget — trimmed the oldest half of the chain and retrying")
					continue
				}
			}
		}

		ticker.Reset(delayBetweenRetries)
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return nil, fmt.Errorf("context canceled while waiting for retry: %w", ctx.Err())
		}
	}

	if fp.streamCb != nil && result.streamID != 0 {
		_ = fp.streamCb(ctx, &StreamMessageChunk{
			Type:     StreamMessageChunkTypeUpdate,
			MsgType:  msgType,
			Content:  result.content,
			Thinking: result.thinking,
			StreamID: result.streamID,
		})
		// don't update stream by ID if we got content separately from tool calls
		// because we stored thinking and content into standalone messages
		if len(result.funcCalls) > 0 && result.content != "" {
			result.streamID = 0
		}
	}

	return &result, nil
}

func (fp *flowProvider) performReflector(
	ctx context.Context,
	optOriginType pconfig.ProviderOptionsType,
	chainID int64,
	taskID, subtaskID *int64,
	chain []llms.MessageContent,
	executor tools.ContextToolsExecutor,
	humanMessage, content, executionContext string,
	iteration int,
) (*callResult, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.flowProvider.performReflector")
	defer span.End()

	var (
		msgChainType = database.MsgchainTypeReflector
		optAgentType = agentByChain[msgChainType]
	)

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(fp.flowID, taskID, subtaskID, logrus.Fields{
		"provider":     fp.Type(),
		"agent":        optAgentType,
		"origin":       optOriginType,
		"msg_chain_id": chainID,
		"iteration":    iteration,
	}))

	if iteration > maxReflectorCallsPerChain {
		msg := "reflector called too many times"
		_, observation := obs.Observer.NewObservation(ctx)
		observation.Event(
			langfuse.WithEventName("reflector limit calls reached"),
			langfuse.WithEventInput(content),
			langfuse.WithEventStatus("failed"),
			langfuse.WithEventLevel(langfuse.ObservationLevelError),
			langfuse.WithEventOutput(msg),
			langfuse.WithEventMetadata(map[string]any{
				"iteration": iteration,
			}),
		)
		logger.WithField("content", content[:min(1000, len(content))]).Warn(msg)
		return nil, fmt.Errorf("%w: %s", ErrAgentModelCall, msg)
	}

	logger.WithField("content", content[:min(1000, len(content))]).Warn("got message instead of tool call")

	reflectorContext := map[string]map[string]any{
		"user": {
			"Message":          content,
			"BarrierToolNames": executor.GetBarrierToolNames(),
		},
		"system": {
			"BarrierTools":     executor.GetBarrierTools(),
			"CurrentTime":      getCurrentTime(),
			"ExecutionContext": executionContext,
		},
	}

	if humanMessage != "" {
		reflectorContext["system"]["Request"] = humanMessage
	}

	ctx, observation := obs.Observer.NewObservation(ctx)
	reflectorAgent := observation.Agent(
		langfuse.WithAgentName("reflector"),
		langfuse.WithAgentInput(content),
		langfuse.WithAgentMetadata(langfuse.Metadata{
			"user_context":   reflectorContext["user"],
			"system_context": reflectorContext["system"],
		}),
	)
	ctx, observation = reflectorAgent.Observation(ctx)

	reflectorEvaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("render reflector agent prompts"),
		langfuse.WithEvaluatorInput(reflectorContext),
		langfuse.WithEvaluatorMetadata(langfuse.Metadata{
			"user_context":   reflectorContext["user"],
			"system_context": reflectorContext["system"],
			"lang":           fp.language,
		}),
	)

	userReflectorTmpl, err := fp.prompter.RenderTemplate(templates.PromptTypeQuestionReflector, reflectorContext["user"])
	if err != nil {
		msg := "failed to get user reflector template"
		return nil, wrapErrorEndEvaluatorSpan(ctx, reflectorEvaluator, msg, err)
	}

	systemReflectorTmpl, err := fp.prompter.RenderTemplate(templates.PromptTypeReflector, reflectorContext["system"])
	if err != nil {
		msg := "failed to get system reflector template"
		return nil, wrapErrorEndEvaluatorSpan(ctx, reflectorEvaluator, msg, err)
	}

	reflectorEvaluator.End(
		langfuse.WithEvaluatorOutput(map[string]any{
			"user_template":   userReflectorTmpl,
			"system_template": systemReflectorTmpl,
		}),
		langfuse.WithEvaluatorStatus("success"),
		langfuse.WithEvaluatorLevel(langfuse.ObservationLevelDebug),
	)

	advice, err := fp.performSimpleChain(ctx, taskID, subtaskID, optAgentType,
		msgChainType, systemReflectorTmpl, userReflectorTmpl)
	if err != nil {
		advice = ToolPlaceholder
	}

	opts := []langfuse.AgentOption{
		langfuse.WithAgentStatus("failed"),
		langfuse.WithAgentOutput(advice),
		langfuse.WithAgentLevel(langfuse.ObservationLevelWarning),
	}
	defer func() {
		reflectorAgent.End(opts...)
	}()

	chain = append(chain, llms.TextParts(llms.ChatMessageTypeHuman, advice))
	// iteration -1 = not an iteration-driven call: the CLM verifier never gates
	// caller-reflector invocations (clmVerifier.shouldRun)
	result, err := fp.callWithRetries(ctx, optOriginType, chainID, taskID, subtaskID, chain, executor, executionContext, -1)
	if err != nil {
		obs.LogErrorOrCancel(logger, err, "failed to call agent chain by reflector")
		level := langfuse.ObservationLevelError
		if errors.Is(err, context.Canceled) {
			level = langfuse.ObservationLevelWarning
		}
		opts = append(opts,
			langfuse.WithAgentStatus(err.Error()),
			langfuse.WithAgentLevel(level),
		)
		return nil, err
	}

	// don't update duration delta for reflector because it's already included in the performAgentChain
	if err := fp.updateMsgChainUsage(ctx, chainID, optOriginType, result.info, 0); err != nil {
		logger.WithError(err).Error("failed to update msg chain usage")
		opts = append(opts,
			langfuse.WithAgentStatus(err.Error()),
			langfuse.WithAgentLevel(langfuse.ObservationLevelError),
		)
		return nil, err
	}

	// preserve reasoning in reflector response using universal pattern
	reflectorMsg := llms.MessageContent{Role: llms.ChatMessageTypeAI}
	if part, ok := aiResponsePart(result.content, result.thinking); ok {
		reflectorMsg.Parts = append(reflectorMsg.Parts, part)
	}
	chain = append(chain, reflectorMsg)
	if len(result.funcCalls) == 0 {
		// Check if we are already in a reflector retry cycle to prevent infinite recursion.
		// This blocks recursive performReflector calls after caller reflector was invoked.
		if isReflectorRetry(ctx) {
			logger.Error("reflector recursion detected: cannot recursively call reflector after caller reflector")
			return nil, fmt.Errorf("%w: reflector recursion detected: LLM returned no tool calls after reflector advice", ErrAgentModelCall)
		}

		return fp.performReflector(ctx, optOriginType, chainID, taskID, subtaskID, chain, executor,
			humanMessage, result.content, executionContext, iteration+1)
	}

	opts = append(opts, langfuse.WithAgentStatus("success"))
	return result, nil
}

func (fp *flowProvider) performCallerReflector(
	ctx context.Context,
	optAgentType pconfig.ProviderOptionsType,
	chainID int64,
	taskID, subtaskID *int64,
	chain []llms.MessageContent,
	executor tools.ContextToolsExecutor,
	executionContext string,
	errs []error,
) (*callResult, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "providers.flowProvider.performCallerReflector")
	defer span.End()

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(fp.flowID, taskID, subtaskID, logrus.Fields{
		"provider":     fp.Type(),
		"agent":        optAgentType,
		"msg_chain_id": chainID,
		"errors_count": len(errs),
	})).WithError(errors.Join(errs...))

	// Check if we are already in a reflector retry cycle to prevent infinite recursion.
	// This blocks repeated calls to performCallerReflector after reflector advice failed.
	if isReflectorRetry(ctx) {
		logger.Error("reflector recursion detected: caller reflector already invoked in this chain")
		return nil, fmt.Errorf("%w: reflector recursion detected: cannot invoke caller reflector again after reflector advice failed", ErrAgentModelCall)
	}

	// Mark context to prevent any further reflector recursion.
	// This flag will be checked in:
	// 1. performCallerReflector (here) - if reflector advice fails again
	// 2. performReflector - before recursive call when no tool calls returned
	ctx = markReflectorRetry(ctx)
	logger = logger.WithContext(ctx)

	logger.Warn("max retries reached, invoking caller reflector for guidance")

	reflectorContent := fmt.Sprintf(
		"I'm having trouble generating a proper tool call response. "+
			"I've attempted %d times but each attempt failed with errors:\n\n%s\n\n"+
			"I'm not sure how to proceed correctly. Should I try a different approach, "+
			"or should I use one of the barrier tools to report this issue?",
		len(errs), errors.Join(errs...).Error(),
	)

	reflectorResult, err := fp.performReflector(
		ctx, optAgentType, chainID, taskID, subtaskID, chain, executor,
		fp.getLastHumanMessage(chain), reflectorContent, executionContext, 1,
	)
	if err == nil {
		return reflectorResult, nil
	}

	return nil, fmt.Errorf("failed to perform caller reflector: %w", err)
}

func (fp *flowProvider) getLastHumanMessage(chain []llms.MessageContent) string {
	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return ""
	}

	slices.Reverse(ast.Sections)
	for _, section := range ast.Sections {
		if section.Header.HumanMessage != nil {
			var hparts []string
			for _, part := range section.Header.HumanMessage.Parts {
				if text, ok := part.(llms.TextContent); ok {
					hparts = append(hparts, text.Text)
				}
			}
			return strings.Join(hparts, "\n")
		}
	}

	return ""
}

func (fp *flowProvider) processAssistantResult(
	ctx context.Context,
	logger *logrus.Entry,
	chainID int64,
	chain []llms.MessageContent,
	result *callResult,
	summarizer csum.Summarizer,
	summarizerHandler tools.SummarizeHandler,
	durationDelta float64,
) error {
	var err error

	processAssistantResultStartTime := time.Now()

	if fp.streamCb != nil {
		if result.streamID == 0 {
			result.streamID = fp.callCounter.Add(1)
		}
		err := fp.streamCb(ctx, &StreamMessageChunk{
			Type:     StreamMessageChunkTypeUpdate,
			MsgType:  database.MsglogTypeAnswer,
			Content:  result.content,
			Thinking: result.thinking,
			StreamID: result.streamID,
		})
		if err != nil {
			return fmt.Errorf("failed to stream assistant result: %w", err)
		}
	}

	if summarizer != nil {
		// it returns the same chain state if error occurs
		chain, err = summarizer.SummarizeChain(ctx, summarizerHandler, chain, fp.tcIDTemplate)
		if err != nil {
			// log swallowed error
			_, observation := obs.Observer.NewObservation(ctx)
			observation.Event(
				langfuse.WithEventName("chain summarization error swallowed"),
				langfuse.WithEventInput(chain),
				langfuse.WithEventStatus(err.Error()),
				langfuse.WithEventLevel(langfuse.ObservationLevelWarning),
				langfuse.WithEventMetadata(langfuse.Metadata{
					"tc_id_template": fp.tcIDTemplate,
					"msg_chain_id":   chainID,
					"error":          err.Error(),
				}),
			)
			logger.WithError(err).Warn("failed to summarize chain")
		}
	}

	// Preserve reasoning for assistant responses using universal pattern
	msg := llms.MessageContent{Role: llms.ChatMessageTypeAI}
	if part, ok := aiResponsePart(result.content, result.thinking); ok {
		msg.Parts = append(msg.Parts, part)
	}
	chain = append(chain, msg)
	durationDelta += time.Since(processAssistantResultStartTime).Seconds()
	if err := fp.updateMsgChain(ctx, pconfig.OptionsTypeAssistant, chainID, chain, durationDelta); err != nil {
		return fmt.Errorf("failed to update msg chain: %w", err)
	}

	return nil
}

func (fp *flowProvider) updateMsgChain(
	ctx context.Context,
	optAgentType pconfig.ProviderOptionsType,
	chainID int64,
	chain []llms.MessageContent,
	durationDelta float64,
) error {
	chainBlob, err := json.Marshal(chain)
	if err != nil {
		return fmt.Errorf("failed to marshal msg chain: %w", err)
	}

	_, err = fp.db.UpdateMsgChain(ctx, database.UpdateMsgChainParams{
		Chain:           chainBlob,
		DurationSeconds: durationDelta,
		Model:           fp.Model(optAgentType),
		ModelProvider:   string(fp.Type()),
		ID:              chainID,
	})
	if err != nil {
		return fmt.Errorf("failed to update msg chain in DB: %w", err)
	}

	return nil
}

func (fp *flowProvider) updateMsgChainUsage(
	ctx context.Context,
	chainID int64,
	optAgentType pconfig.ProviderOptionsType,
	info map[string]any,
	durationDelta float64,
) error {
	usage := fp.GetUsage(info)
	if usage.IsZero() {
		return nil
	}

	price := fp.GetPriceInfo(optAgentType)
	if price != nil {
		usage.UpdateCost(price)
	}
	fp.recordLedgerUsage(ctx, usage)

	_, err := fp.db.UpdateMsgChainUsage(ctx, database.UpdateMsgChainUsageParams{
		UsageIn:         usage.Input,
		UsageOut:        usage.Output,
		UsageCacheIn:    usage.CacheRead,
		UsageCacheOut:   usage.CacheWrite,
		UsageCostIn:     usage.CostInput,
		UsageCostOut:    usage.CostOutput,
		DurationSeconds: durationDelta,
		ID:              chainID,
	})
	if err != nil {
		return fmt.Errorf("failed to update msg chain usage in DB: %w", err)
	}

	return nil
}

// storeToGraphiti stores messages to Graphiti with timeout
func (fp *flowProvider) storeToGraphiti(
	ctx context.Context,
	observation langfuse.Observation,
	groupID string,
	messages []graphiti.Message,
) error {
	if fp.graphitiClient == nil || !fp.graphitiClient.IsEnabled() {
		return nil
	}

	if fp.cfg != nil && fp.cfg.GraphitiOutboxEnabled {
		return fp.enqueueGraphitiOutbox(ctx, groupID, messages)
	}

	storeCtx, cancel := context.WithTimeout(ctx, fp.graphitiClient.GetTimeout())
	defer cancel()

	err := fp.graphitiClient.AddMessages(storeCtx, graphiti.AddMessagesRequest{
		GroupID:  groupID,
		Messages: messages,
		Observation: &graphiti.Observation{
			ID:      observation.ID(),
			TraceID: observation.TraceID(),
			Time:    time.Now().UTC(),
		},
	})
	if err != nil {
		logrus.WithError(err).
			WithField("group_id", groupID).
			Warn("failed to store messages to graphiti")
	}

	return err
}

// storeAgentResponseToGraphiti stores agent response to Graphiti
func (fp *flowProvider) storeAgentResponseToGraphiti(
	ctx context.Context,
	groupID string,
	agentType pconfig.ProviderOptionsType,
	result *callResult,
	taskID, subtaskID *int64,
	chainID int64,
) {
	if fp.graphitiClient == nil || !fp.graphitiClient.IsEnabled() {
		return
	}

	if !shouldStoreAgentToGraphiti(agentType) {
		return
	}

	if result.content == "" {
		return
	}

	// A tool batch buffered before a final response has to reach the outbox first,
	// so the graph keeps the order response -> tools -> next response. A response
	// that still carries tool calls keeps the batch open: the model often prefixes
	// every call with a sentence, and flushing there would reduce batches to one item.
	if len(result.funcCalls) == 0 {
		fp.flushGraphitiToolBatches(groupID)
	}

	tmpl, err := templates.ReadGraphitiTemplate("agent_response.tmpl")
	if err != nil {
		logrus.WithError(err).Warn("failed to read agent response template for graphiti")
		return
	}

	content, err := templates.RenderPrompt("agent_response", tmpl, map[string]any{
		"AgentType": string(agentType),
		"Response":  result.content,
		"TaskID":    templateScopeID(taskID),
		"SubtaskID": templateScopeID(subtaskID),
	})
	if err != nil {
		logrus.WithError(err).Warn("failed to render agent response template for graphiti")
		return
	}

	parts := []string{fmt.Sprintf("PentAGI %s agent execution in flow %d", agentType, fp.flowID)}
	if taskID != nil {
		parts = append(parts, fmt.Sprintf("task %d", *taskID))
	}
	if subtaskID != nil {
		parts = append(parts, fmt.Sprintf("subtask %d", *subtaskID))
	}
	sourceDescription := strings.Join(parts, ", ")

	messages := []graphiti.Message{
		{
			Content:           content,
			Author:            fmt.Sprintf("%s Agent", string(agentType)),
			Timestamp:         time.Now(),
			Name:              "agent_response",
			SourceDescription: sourceDescription,
		},
	}
	logrus.WithField("messages", messages).Debug("storing agent response to graphiti")

	ctx, observation := obs.Observer.NewObservation(ctx)
	storeEvaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("store messages to graphiti"),
		langfuse.WithEvaluatorInput(messages),
		langfuse.WithEvaluatorMetadata(langfuse.Metadata{
			"group_id":     groupID,
			"agent_type":   agentType,
			"task_id":      taskID,
			"subtask_id":   subtaskID,
			"msg_chain_id": chainID,
		}),
	)

	ctx, observation = storeEvaluator.Observation(ctx)
	if err := fp.storeToGraphiti(ctx, observation, groupID, messages); err != nil {
		storeEvaluator.End(
			langfuse.WithEvaluatorStatus(err.Error()),
			langfuse.WithEvaluatorLevel(langfuse.ObservationLevelError),
		)
		return
	}

	storeEvaluator.End(
		langfuse.WithEvaluatorStatus("success"),
	)
}

// storeToolExecutionToGraphiti stores tool execution to Graphiti
func (fp *flowProvider) storeToolExecutionToGraphiti(
	ctx context.Context,
	groupID string,
	agentType pconfig.ProviderOptionsType,
	toolCall llms.ToolCall,
	response string,
	execErr error,
	executor tools.ContextToolsExecutor,
	taskID, subtaskID *int64,
	chainID int64,
) {
	if fp.graphitiClient == nil || !fp.graphitiClient.IsEnabled() {
		return
	}

	if toolCall.FunctionCall == nil {
		return
	}

	if !shouldStoreAgentToGraphiti(agentType) {
		return
	}

	funcName := toolCall.FunctionCall.Name
	if isMetaToolForGraphiti(funcName) {
		return
	}
	funcArgs := toolCall.FunctionCall.Arguments
	batched, batchResultChars := fp.graphitiBatchDecision(funcName)

	registryDefs := tools.GetRegistryDefinitions()
	toolDef, ok := registryDefs[funcName]
	description := ""
	if ok {
		description = toolDef.Description
	}

	isBarrier := executor.IsBarrierFunction(funcName)

	status := "success"
	if execErr != nil {
		status = "failure"
		response = fmt.Sprintf("Error: %s", execErr.Error())
	}

	renderResponse := response
	renderDescription := description
	if batched {
		renderResponse = truncateGraphitiBatchResult(response, batchResultChars)
		if len(renderDescription) > graphitiBatchDescriptionChars {
			renderDescription = truncateUTF8(renderDescription, graphitiBatchDescriptionChars) + "..."
		}
	}

	toolExecTmpl, err := templates.ReadGraphitiTemplate("tool_execution.tmpl")
	if err != nil {
		logrus.WithError(err).Warn("failed to read tool execution template for graphiti")
		return
	}

	toolExecContent, err := templates.RenderPrompt("tool_execution", toolExecTmpl, map[string]any{
		"ToolName":    funcName,
		"Description": renderDescription,
		"IsBarrier":   isBarrier,
		"Arguments":   funcArgs,
		"AgentType":   string(agentType),
		"Status":      status,
		"Result":      renderResponse,
		"TaskID":      templateScopeID(taskID),
		"SubtaskID":   templateScopeID(subtaskID),
	})
	if err != nil {
		logrus.WithError(err).Warn("failed to render tool execution template for graphiti")
		return
	}

	if batched {
		fp.enqueueGraphitiToolBatch(groupID, agentType, funcName, toolExecContent, taskID, subtaskID, time.Now())
		return
	}

	parts := []string{fmt.Sprintf("PentAGI tool execution in flow %d", fp.flowID)}
	if taskID != nil {
		parts = append(parts, fmt.Sprintf("task %d", *taskID))
	}
	if subtaskID != nil {
		parts = append(parts, fmt.Sprintf("subtask %d", *subtaskID))
	}
	sourceDescription := strings.Join(parts, ", ")

	messages := []graphiti.Message{
		{
			Content:           toolExecContent,
			Author:            fmt.Sprintf("%s Agent", string(agentType)),
			Timestamp:         time.Now(),
			Name:              fmt.Sprintf("tool_execution_%s", funcName),
			SourceDescription: sourceDescription,
		},
	}

	ctx, observation := obs.Observer.NewObservation(ctx)
	storeEvaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("store tool execution to graphiti"),
		langfuse.WithEvaluatorInput(messages),
		langfuse.WithEvaluatorMetadata(langfuse.Metadata{
			"group_id":     groupID,
			"agent_type":   agentType,
			"tool_name":    funcName,
			"tool_args":    funcArgs,
			"task_id":      taskID,
			"subtask_id":   subtaskID,
			"msg_chain_id": chainID,
		}),
	)

	ctx, observation = storeEvaluator.Observation(ctx)
	if err := fp.storeToGraphiti(ctx, observation, groupID, messages); err != nil {
		storeEvaluator.End(
			langfuse.WithEvaluatorStatus(err.Error()),
			langfuse.WithEvaluatorLevel(langfuse.ObservationLevelError),
		)
		return
	}

	storeEvaluator.End(
		langfuse.WithEvaluatorStatus("success"),
	)
}

// templateScopeID keeps a missing id out of the graphiti templates: text/template prints a nil
// pointer as "<nil>", and an assistant turn has no task, a generator or refiner run no subtask.
func templateScopeID(id *int64) string {
	if id == nil {
		return "-"
	}
	return strconv.FormatInt(*id, 10)
}

func aiResponsePart(content string, thinking *reasoning.ContentReasoning) (llms.ContentPart, bool) {
	if !thinking.IsEmpty() {
		return llms.TextPartWithReasoning(content, thinking), true
	}

	if content != "" {
		return llms.TextPart(content), true
	}

	return nil, false
}

func correctorFailure(ctx context.Context, correctorErr error, funcName string, funcExecErr error) error {
	if errors.Is(correctorErr, context.Canceled) || ctx.Err() != nil {
		return correctorErr
	}
	return fmt.Errorf("failed to exec function '%s' and could not correct its arguments: %w", funcName, funcExecErr)
}
