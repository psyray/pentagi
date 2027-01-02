package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"pentagi/pkg/cast"
	"pentagi/pkg/csum"
	"pentagi/pkg/database"
	"pentagi/pkg/docker"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/observability/langfuse"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/templates"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
	"github.com/vxcontrol/langchaingo/llms"
)

const (
	RepeatingToolCallThreshold = 3
	// FailureThreshold is the number of consecutive same-tool calls producing an
	// identical normalized output fingerprint (no progress / repeated error such
	// as "FILEERROR=1") before a pivot directive is injected into the tool
	// response. If the agent keeps producing the same output after
	// maxDirectivesBeforeAbort pivot directives, the chain is aborted to force
	// the reflector to restructure the approach.
	FailureThreshold = 5
	// maxDirectivesBeforeAbort is the number of pivot directives injected (each
	// after FailureThreshold identical outputs) before the chain is hard-aborted.
	// 1 means: one soft directive, then if the agent re-loops the same output
	// FailureThreshold more times, abort. Total same-output calls before abort =
	// FailureThreshold * (maxDirectivesBeforeAbort + 1).
	maxDirectivesBeforeAbort     = 1
	maxQASectionsAfterRestore    = 3
	keepQASectionsAfterRestore   = 1
	lastSecBytesAfterRestore     = 16 * 1024 // 16 KB
	maxBPBytesAfterRestore       = 8 * 1024  // 8 KB
	maxQABytesAfterRestore       = 20 * 1024 // 20 KB
	msgLogResultSummarySizeLimit = 70 * 1024 // 70 KB
	msgLogResultEntrySizeLimit   = 1024      // 1 KB
	extractLastMessagesCount     = 30
	extractToolCallsCount        = 10
	toolCallsHistorySeparator    = "---------------TOOL_CALLS_HISTORY---------------"
	ChainContinuationMessage     = "Continue from where we left off"
)

type dummyMessage struct {
	Message string `json:"message"`
}

func toolCallIDTemplateOrDefault(template string) string {
	if template != "" {
		return template
	}

	return cast.ToolCallIDTemplate
}

func isToolCallingRefused(err error) bool {
	return err != nil && strings.Contains(err.Error(), "does not support tools")
}

func wrapToolCallIDTemplateError(err error) error {
	if err == nil {
		return nil
	}
	if isToolCallingRefused(err) {
		return fmt.Errorf(
			"failed to determine tool call ID template: the selected model "+
				"does not support tool/function calling, which PentAGI requires "+
				"for tool execution in flows and assistant sessions; select an "+
				"Ollama model whose metadata advertises tool/function calling "+
				"support and update the provider configuration: %w",
			err)
	}
	return fmt.Errorf("failed to determine tool call ID template: %w", err)
}

type reflectorRetryContextKey struct{}

// isReflectorRetry checks if we are already in a reflector retry cycle
func isReflectorRetry(ctx context.Context) bool {
	if isRetry, ok := ctx.Value(reflectorRetryContextKey{}).(bool); ok {
		return isRetry
	}
	return false
}

// markReflectorRetry marks context as being in a reflector retry cycle
func markReflectorRetry(ctx context.Context) context.Context {
	return context.WithValue(ctx, reflectorRetryContextKey{}, true)
}

type repeatingDetector struct {
	funcCalls []llms.FunctionCall
	// lastResponse is what the tool answered on the last call that reached it,
	// kept so a repeat can hand that answer back instead of replacing it with a
	// notice. The answer is usually the only thing that explains the repetition
	// -- a tool that does not exist says so, and the model never saw it.
	lastResponse string
}

func (rd *repeatingDetector) detect(toolCall llms.ToolCall) bool {
	if toolCall.FunctionCall == nil {
		return false
	}

	funcCall := rd.clearCallArguments(toolCall.FunctionCall)

	if len(rd.funcCalls) == 0 {
		rd.funcCalls = append(rd.funcCalls, funcCall)
		return false
	}

	lastToolCall := rd.funcCalls[len(rd.funcCalls)-1]
	if lastToolCall.Name != funcCall.Name || lastToolCall.Arguments != funcCall.Arguments {
		rd.funcCalls = []llms.FunctionCall{funcCall}
		rd.lastResponse = ""
		return false
	}

	rd.funcCalls = append(rd.funcCalls, funcCall)

	return len(rd.funcCalls) >= RepeatingToolCallThreshold
}

// repeatingToolResponse is what a repeated tool call is answered with.
//
// It hands back the answer the tool actually gave, when there is one. Replacing
// that answer with a notice costs the model the diagnosis: in the case that
// produced this guard's only observed aborts, the suppressed answer was the
// executor's own "not found in available tools list", so the model was told
// seven times that it was repeating and never once what was wrong.
func repeatingToolResponse(funcName string, repeats int, previous string) string {
	if previous == "" {
		return fmt.Sprintf("tool call '%s' is repeating, please try another tool", funcName)
	}

	return fmt.Sprintf(
		"you have called '%s' with identical arguments %d times and it answered the same way each "+
			"time. Here is that answer again:\n\n%s\n\nIt will not change. Alter the arguments, "+
			"use a different tool, or answer from what you already have.",
		funcName, repeats, previous[:min(len(previous), repeatEchoLimit)])
}

func (rd *repeatingDetector) clearCallArguments(toolCall *llms.FunctionCall) llms.FunctionCall {
	var v map[string]any
	if err := json.Unmarshal([]byte(toolCall.Arguments), &v); err != nil {
		return *toolCall
	}

	delete(v, "message")
	var keys []string
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buffer strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&buffer, "%s: %v\n", k, v[k])
	}

	return llms.FunctionCall{
		Name:      toolCall.Name,
		Arguments: buffer.String(),
	}
}

// failureDetector tracks consecutive same-tool calls producing an identical
// normalized output fingerprint. Unlike repeatingDetector (which keys on the
// tool CALL identity), this keys on the tool RESULT: it catches the case where
// an agent keeps invoking the same primitive with different arguments that all
// return the same dead-end output (e.g. terminal returning "FILEERROR=1" for
// every PJL FSDOWNLOAD variant). When the tool name changes or the fingerprint
// changes (real progress), the counter resets.
type failureDetector struct {
	toolName           string
	fingerprint        string
	count              int
	directivesInjected int // number of pivot directives injected for the current (tool,fingerprint) loop
}

var (
	// fpDigitsRe collapses digits to '#' so volatile values (pids, ports,
	// timestamps, byte counts, exit codes) do not break fingerprint equality.
	fpDigitsRe = regexp.MustCompile(`[0-9]+`)
	// fpWhitespaceRe collapses runs of whitespace to a single space.
	fpWhitespaceRe = regexp.MustCompile(`\s+`)
)

// detect records a tool execution result and reports whether the same tool has
// produced the same fingerprint at least FailureThreshold times in a row.
// Returns (triggered, count). A change of tool or fingerprint (real progress)
// resets the count AND the directivesInjected counter (progress forgives past
// pivot directives). Empty/whitespace-only responses fingerprint to "" and
// reset the counters (they are not counted as no-progress).
func (fd *failureDetector) detect(toolName, response string) (bool, int) {
	fp := fingerprintResponse(response)
	if fp == "" || toolName != fd.toolName || fp != fd.fingerprint {
		fd.toolName = toolName
		fd.fingerprint = fp
		fd.count = 1
		fd.directivesInjected = 0 // progress (different output/tool) → forgive past directives
		return false, 1
	}
	fd.count++
	return fd.count >= FailureThreshold, fd.count
}

// softReset clears the consecutive count after a pivot directive has been
// injected, giving the agent a fresh window to try a different approach — but
// keeps directivesInjected so a repeated loop escalates to a hard abort.
// toolName and fingerprint are preserved so the next identical-output call
// resumes counting toward the next trigger.
func (fd *failureDetector) softReset() {
	fd.count = 0
}

// reset fully clears the detector (used by tests).
func (fd *failureDetector) reset() {
	fd.toolName = ""
	fd.fingerprint = ""
	fd.count = 0
	fd.directivesInjected = 0
}

// fingerprintResponse normalizes a tool response for no-progress detection:
// lowercase, digits -> '#', whitespace collapsed, then FNV-64a hashed so we
// compare fingerprints by equality without storing raw output. Returns "" for
// empty/whitespace-only responses (treated as non-matching, resets the counter).
func fingerprintResponse(response string) string {
	if len(response) == 0 {
		return ""
	}
	s := strings.ToLower(response)
	s = fpDigitsRe.ReplaceAllString(s, "#")
	s = fpWhitespaceRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if len(s) == 0 {
		return ""
	}
	h := fnv.New64a()
	h.Write([]byte(s))
	return fmt.Sprintf("%016x", h.Sum64())
}

type executionMonitorBuilder func() *executionMonitor

// executionMonitor detects when to invoke mentor (adviser agent) for execution monitoring
type executionMonitor struct {
	sameToolCount  int
	totalCallCount int
	lastToolName   string
	sameThreshold  int
	totalThreshold int
	enabled        bool
}

// shouldInvokeMentor checks if mentor (adviser agent) should be invoked based on tool call patterns
func (emd *executionMonitor) shouldInvokeMentor(toolCall llms.ToolCall) bool {
	if !emd.enabled || toolCall.FunctionCall == nil {
		return false
	}

	emd.totalCallCount++

	if toolCall.FunctionCall.Name == emd.lastToolName {
		emd.sameToolCount++
	} else {
		emd.sameToolCount = 1
		emd.lastToolName = toolCall.FunctionCall.Name
	}

	return emd.sameToolCount >= emd.sameThreshold || emd.totalCallCount >= emd.totalThreshold
}

// reset resets the execution monitor state after mentor (adviser agent) invocation
func (emd *executionMonitor) reset() {
	emd.sameToolCount = 0
	emd.totalCallCount = 0
	emd.lastToolName = ""
}

// adviserVerdict is the state the adviser (mentor) emitted for a consultation.
type adviserVerdict int

const (
	adviserVerdictUnknown adviserVerdict = iota
	adviserVerdictPlan
	adviserVerdictExec
	adviserVerdictClose
	adviserVerdictAbort
)

// parseAdviserVerdict extracts the state the adviser emitted. The adviser is
// instructed (verdict_state_machine prompt block) to emit one state per
// consultation, in practice as "## Verdict: CLOSE" or "**Verdict: PLAN**". It
// takes the LAST "Verdict: ..." occurrence (the final decision), and treats an
// explicit completion-lag verdict as a close request. Returns unknown when no
// state is present, so the caller never forces a close on a bare analysis.
func parseAdviserVerdict(answer string) adviserVerdict {
	lower := strings.ToLower(answer)
	if lower == "" {
		return adviserVerdictUnknown
	}

	last := adviserVerdictUnknown
	parts := strings.Split(lower, "verdict")
	for i := 1; i < len(parts); i++ {
		head := strings.TrimLeft(parts[i], " :-*\t\r\n")
		switch {
		case strings.HasPrefix(head, "close"):
			last = adviserVerdictClose
		case strings.HasPrefix(head, "abort"):
			last = adviserVerdictAbort
		case strings.HasPrefix(head, "exec"):
			last = adviserVerdictExec
		case strings.HasPrefix(head, "plan"):
			last = adviserVerdictPlan
		}
	}
	if last != adviserVerdictUnknown {
		return last
	}
	if strings.Contains(lower, "completion lag") || strings.Contains(lower, "completion_lag") {
		return adviserVerdictClose
	}

	return adviserVerdictUnknown
}

// closureDecision is the outcome of a closure-detector evaluation.
type closureDecision int

const (
	closureContinue closureDecision = iota // keep running normally
	closureVerify                          // a close signal is idle-confirmed: ask the completion critic
	closureForce                           // verified: enter the graceful shutdown phase now
	closureAbort                           // the adviser declared the task impossible: graceful shutdown, no critic
)

// maxCompletionCriticCalls caps the adversarial completion checks per agent
// chain. A critic that keeps rejecting must not be re-asked forever: after this
// many calls the chain keeps working until the model or the adviser raises a
// new close signal.
const maxCompletionCriticCalls = 2

// closureDetector turns an adviser close verdict into a VERIFIED decision instead
// of a blind order. Two stages gate the forced closure so a subtask that is still
// making progress (a long exploitation, a slow web chain, a code audit) is never
// cut:
//
//  1. deterministic: when the critic is disabled, a close verdict only counts
//     once the subtask is idle on new evidence, i.e. no new tool-output
//     fingerprint for minIdleCalls calls. A subtask that keeps producing distinct
//     output is still progressing, so the close signal is ignored (the counter is
//     not incremented).
//  2. adversarial: when the critic is enabled, consecutive close verdicts ask an
//     independent completion critic to confirm the objective is genuinely met,
//     regardless of new tool output. New-but-redundant evidence (re-reading the
//     same file, re-running the same check) is exactly what a completion-lag
//     chain produces, so the idle gate cannot be the only trigger.
//
// A PLAN or EXEC verdict resets the close counter. There is no tool-call cap: a
// long subtask is not a blocked subtask.
type closureDetector struct {
	enabled        bool
	closeThreshold int  // consecutive close verdicts required
	minIdleCalls   int  // idle tool calls (no new output fingerprint) required when the critic is off
	criticEnabled  bool // require the stage-2 completion critic before forcing
	abortLimit     int  // consecutive ABORT verdicts required for a blocked shutdown

	closeSignals    int
	abortSignals    int
	lastFingerprint string
	idleCalls       int
	criticConfirmed bool
	criticCalls     int // completion critic invocations in this chain
	lastRejection   string

	// onChange persists the closure state of the subtask after each change.
	onChange func(closureState)
}

// observeResult records a tool output. A new distinct fingerprint means the
// subtask is still producing new evidence (progress), which resets the idle
// count; an identical or empty output counts as idle.
func (cd *closureDetector) observeResult(result string) {
	defer cd.persistState()

	fp := outputFingerprint(result)
	if fp != "" && fp != cd.lastFingerprint {
		cd.lastFingerprint = fp
		cd.idleCalls = 0

		return
	}
	cd.idleCalls++
}

// observeVerdict records an adviser (mentor) answer. A close verdict (CLOSE or
// completion lag) increments the consecutive counter; an explicit PLAN or EXEC
// resets it, so only a persisting close request is ever considered. An answer
// with no state (bare analysis) leaves the counter untouched.
func (cd *closureDetector) observeVerdict(adviserAnswer string) {
	defer cd.persistState()

	switch parseAdviserVerdict(adviserAnswer) {
	case adviserVerdictClose:
		cd.closeSignals++
	case adviserVerdictAbort:
		cd.abortSignals++
	case adviserVerdictPlan, adviserVerdictExec:
		cd.closeSignals = 0
		cd.abortSignals = 0
		cd.criticConfirmed = false
	}
}

// evaluate reports what the harness must do before the next model call.
func (cd *closureDetector) evaluate() closureDecision {
	if !cd.enabled {
		return closureContinue
	}
	if cd.criticConfirmed {
		return closureForce
	}
	if cd.abortLimit > 0 && cd.abortSignals >= cd.abortLimit {
		return closureAbort
	}
	if cd.closeSignals < cd.closeThreshold {
		return closureContinue
	}

	if cd.criticEnabled {
		if cd.criticCalls >= maxCompletionCriticCalls {
			return closureContinue
		}

		return closureVerify
	}

	if cd.idleCalls >= cd.minIdleCalls {
		return closureForce
	}

	return closureContinue
}

// confirm records that the completion critic agreed the objective is met.
func (cd *closureDetector) confirm() {
	cd.criticCalls++
	cd.criticConfirmed = true
	cd.lastRejection = ""
	cd.persistState()
}

// reject records that the close signal was not honoured (fresh evidence, or the
// completion critic found the objective is not met yet). The counter is reset so
// the chain keeps working until a new close signal is raised.
func (cd *closureDetector) reject() {
	cd.rejectWithReason("")
}

func (cd *closureDetector) rejectWithReason(reason string) {
	cd.criticCalls++
	cd.closeSignals = 0
	cd.criticConfirmed = false
	cd.lastRejection = reason
	cd.persistState()
}

// outputFingerprint hashes a tool output for the idle-on-evidence check and the
// progress watchdog. The output is normalized first (P4.1): volatile tokens such
// as timestamps, ANSI escapes, durations, PIDs and labeled nonces are rewritten
// to placeholders so a loop that prints the same result with a new timestamp does
// not produce a new fingerprint and re-arm the window forever. Returns "" for
// empty output.
func outputFingerprint(result string) string {
	s := strings.TrimSpace(normalizeProgressOutput(result))
	if s == "" {
		return ""
	}
	h := fnv.New64a()
	h.Write([]byte(s))

	return fmt.Sprintf("%016x", h.Sum64())
}

// completionVerdict is the critic's answer to the adversarial completion check.
type completionVerdict int

const (
	completionUnknown completionVerdict = iota
	completionIncomplete
	completionComplete
)

// parseCompletionVerdict extracts the completion critic's verdict. The critic
// prompt mandates a final line "Completion: COMPLETE" or "Completion:
// INCOMPLETE"; INCOMPLETE is matched first because it embeds COMPLETE. A missing
// line yields unknown, so the caller keeps working (never force on a doubt).
func parseCompletionVerdict(answer string) completionVerdict {
	lower := strings.ToLower(answer)
	var structured struct {
		Completion string `json:"completion"`
		Verdict    string `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(answer)), &structured); err == nil {
		switch {
		case strings.HasPrefix(strings.ToLower(strings.TrimSpace(structured.Completion)), "incomplete"):
			return completionIncomplete
		case strings.HasPrefix(strings.ToLower(strings.TrimSpace(structured.Completion)), "complete"):
			return completionComplete
		case strings.EqualFold(strings.TrimSpace(structured.Verdict), "incomplete"):
			return completionIncomplete
		case strings.EqualFold(strings.TrimSpace(structured.Verdict), "complete"):
			return completionComplete
		}
	}

	verdict := completionUnknown
	parts := strings.Split(lower, "completion")
	for i := 1; i < len(parts); i++ {
		head := strings.TrimLeft(parts[i], " :-*\"\t\r\n")
		switch {
		case strings.HasPrefix(head, "incomplete"):
			verdict = completionIncomplete
		case strings.HasPrefix(head, "complete"):
			verdict = completionComplete
		}
	}

	return verdict
}

// parseCompletionMissing extracts the concrete gaps the critic named after a
// "Missing:" or "Missing items:" label, so the rejection message can name them.
func parseCompletionMissing(answer string) string {
	lines := strings.Split(answer, "\n")
	var missing []string
	collecting := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if idx := strings.Index(lower, "missing"); idx >= 0 && strings.Contains(lower[:idx+len("missing")], "missing") {
			rest := strings.TrimLeft(trimmed[idx+len("missing"):], " :\t-*")
			collecting = true
			if rest != "" {
				missing = append(missing, rest)
			}
			continue
		}
		if collecting {
			if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "completion:") {
				break
			}
			missing = append(missing, trimmed)
		}
	}

	return cutString(strings.Join(missing, "; "), 400)
}

// closureRejectionMessage is what the harness injects when a close signal was
// not honoured (fresh evidence, or the completion critic found gaps). It names
// the reason so the agent knows why it keeps working instead of closing.
func closureRejectionMessage(reason string) llms.MessageContent {
	if reason == "" {
		reason = "the objective is not met yet"
	}

	return llms.MessageContent{
		Role: llms.ChatMessageTypeHuman,
		Parts: []llms.ContentPart{
			llms.TextContent{Text: "[harness: closure-verification] A close was requested for this subtask but the harness did not honour it: " +
				reason + ". Keep working toward the objective and close only once it is genuinely met."},
		},
	}
}

func (fp *flowProvider) getTasksInfo(ctx context.Context, taskID int64) (*tasksInfo, error) {
	var (
		err  error
		info tasksInfo
	)

	ctx, observation := obs.Observer.NewObservation(ctx)
	evaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("get tasks info"),
		langfuse.WithEvaluatorInput(map[string]any{
			"task_id": taskID,
		}),
	)
	ctx, _ = evaluator.Observation(ctx)

	info.Tasks, err = fp.db.GetFlowTasks(ctx, fp.flowID)
	if err != nil {
		return nil, wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to get flow tasks", err)
	}

	for idx, t := range info.Tasks {
		if t.ID == taskID {
			info.Task = t
			info.Tasks = append(info.Tasks[:idx], info.Tasks[idx+1:]...)
			break
		}
	}

	info.Subtasks, err = fp.db.GetFlowSubtasks(ctx, fp.flowID)
	if err != nil {
		return nil, wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to get flow subtasks", err)
	}

	evaluator.End(
		langfuse.WithEvaluatorOutput(map[string]any{
			"task":           info.Task,
			"subtasks":       info.Subtasks,
			"tasks_count":    len(info.Tasks),
			"subtasks_count": len(info.Subtasks),
		}),
		langfuse.WithEvaluatorStatus("success"),
		langfuse.WithEvaluatorLevel(langfuse.ObservationLevelDebug),
	)

	return &info, nil
}

func (fp *flowProvider) getSubtasksInfo(taskID int64, subtasks []database.Subtask) *subtasksInfo {
	var info subtasksInfo
	for _, subtask := range subtasks {
		if subtask.TaskID != taskID && taskID != 0 {
			continue
		}

		switch subtask.Status {
		case database.SubtaskStatusCreated:
			info.Planned = append(info.Planned, subtask)
		case database.SubtaskStatusFinished, database.SubtaskStatusFailed:
			info.Completed = append(info.Completed, subtask)
		default:
			info.Subtask = &subtask
		}
	}

	return &info
}

func (fp *flowProvider) updateMsgChainResult(chain []llms.MessageContent, name, result string) ([]llms.MessageContent, error) {
	if len(chain) == 0 {
		return []llms.MessageContent{llms.TextParts(llms.ChatMessageTypeHuman, result)}, nil
	}

	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return nil, fmt.Errorf("failed to create chain ast: %w", err)
	}

	lastSection := ast.Sections[len(ast.Sections)-1]
	if len(lastSection.Body) == 0 {
		ast.AppendHumanMessage(result)
		return ast.Messages(), nil
	}

	lastBody := lastSection.Body[len(lastSection.Body)-1]
	switch lastBody.Type {
	case cast.Completion, cast.Summarization:
		ast.AppendHumanMessage(result)
		return ast.Messages(), nil
	case cast.RequestResponse:
		for _, msg := range lastBody.ToolMessages {
			for pdx, part := range msg.Parts {
				toolCallResp, ok := part.(llms.ToolCallResponse)
				if !ok {
					continue
				}

				if toolCallResp.Name == name {
					toolCallResp.Content = result
					msg.Parts[pdx] = toolCallResp
					return ast.Messages(), nil
				}
			}
		}

		ast.AppendHumanMessage(result)
		return ast.Messages(), nil
	default:
		return nil, fmt.Errorf("unknown message type: %d", lastBody.Type)
	}
}

// Makes chain consistent by adding default responses for any pending tool calls
func (fp *flowProvider) ensureChainConsistency(chain []llms.MessageContent) ([]llms.MessageContent, error) {
	if len(chain) == 0 {
		return chain, nil
	}

	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return nil, fmt.Errorf("failed to create chain ast: %w", err)
	}

	return ast.Messages(), nil
}

func (fp *flowProvider) getTaskPrimaryAgentChainSummary(
	ctx context.Context,
	taskID int64,
	summarizerHandler tools.SummarizeHandler,
) (string, error) {
	ctx, observation := obs.Observer.NewObservation(ctx)
	evaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("get task primary agent chain summary"),
		langfuse.WithEvaluatorInput(map[string]any{
			"task_id": taskID,
		}),
	)
	ctx, _ = evaluator.Observation(ctx)

	msgChain, err := fp.db.GetFlowTaskTypeLastMsgChain(ctx, database.GetFlowTaskTypeLastMsgChainParams{
		FlowID: fp.flowID,
		TaskID: database.Int64ToNullInt64(&taskID),
		Type:   database.MsgchainTypePrimaryAgent,
	})
	if err != nil || isEmptyChain(msgChain.Chain) {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to get task primary agent chain", err)
	}

	chain := []llms.MessageContent{}
	if err := json.Unmarshal(msgChain.Chain, &chain); err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to unmarshal task primary agent chain", err)
	}

	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to create refiner chain ast", err)
	}

	var humanMessages, aiMessages []llms.MessageContent
	for _, section := range ast.Sections {
		if section.Header.HumanMessage != nil {
			humanMessages = append(humanMessages, *section.Header.HumanMessage)
		}
		for _, pair := range section.Body {
			aiMessages = append(aiMessages, pair.Messages()...)
		}
	}

	humanSummary, err := csum.GenerateSummary(ctx, summarizerHandler, humanMessages, nil)
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to generate human summary", err)
	}

	aiSummary, err := csum.GenerateSummary(ctx, summarizerHandler, humanMessages, aiMessages)
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to generate ai summary", err)
	}

	summary := fmt.Sprintf(`## Task Summary

### User Requirements
*Summarized input from user:*

%s

### Execution Results
*Summarized actions and outcomes:*

%s`, humanSummary, aiSummary)

	evaluator.End(
		langfuse.WithEvaluatorOutput(summary),
		langfuse.WithEvaluatorStatus("success"),
		langfuse.WithEvaluatorLevel(langfuse.ObservationLevelDebug),
	)

	return summary, nil
}

func (fp *flowProvider) getTaskMsgLogsSummary(
	ctx context.Context,
	taskID int64,
	summarizerHandler tools.SummarizeHandler,
) (string, error) {
	ctx, observation := obs.Observer.NewObservation(ctx)
	evaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("get task msg logs summary"),
		langfuse.WithEvaluatorInput(map[string]any{
			"task_id": taskID,
			"flow_id": fp.flowID,
		}),
	)
	ctx, _ = evaluator.Observation(ctx)

	msgLogs, err := fp.db.GetTaskMsgLogs(ctx, database.Int64ToNullInt64(&taskID))
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to get task msg logs", err)
	}

	if len(msgLogs) == 0 {
		evaluator.End(
			langfuse.WithEvaluatorOutput("no msg logs"),
			langfuse.WithEvaluatorStatus("success"),
			langfuse.WithEvaluatorLevel(langfuse.ObservationLevelDebug),
		)
		return "no msg logs", nil
	}

	// truncate msg logs result to cut down the size the message to summarize
	for _, msgLog := range msgLogs {
		if len(msgLog.Result) > msgLogResultEntrySizeLimit {
			msgLog.Result = msgLog.Result[:msgLogResultEntrySizeLimit] + textTruncateMessage
		}
	}

	message, err := fp.prompter.RenderTemplate(templates.PromptTypeExecutionLogs, map[string]any{
		"MsgLogs": msgLogs,
	})
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to render task msg logs template", err)
	}

	limit := fp.summarizerInputByteLimit(0)
	if limit <= 0 {
		limit = msgLogResultSummarySizeLimit
	}

	for l := len(msgLogs) / 2; l > 2; l /= 2 {
		if len(message) < limit {
			break
		}

		msgLogs = msgLogs[len(msgLogs)-l:]
		message, err = fp.prompter.RenderTemplate(templates.PromptTypeExecutionLogs, map[string]any{
			"MsgLogs": msgLogs,
		})
		if err != nil {
			return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to render task msg logs template", err)
		}
	}

	summary, err := summarizerHandler(ctx, message)
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to summarize task msg logs", err)
	}

	evaluator.End(
		langfuse.WithEvaluatorOutput(summary),
		langfuse.WithEvaluatorStatus("success"),
		langfuse.WithEvaluatorLevel(langfuse.ObservationLevelDebug),
	)

	return summary, nil
}

func isFreshWorkerChainType(msgChainType database.MsgchainType) bool {
	switch msgChainType {
	case database.MsgchainTypePrimaryAgent,
		database.MsgchainTypeCoder,
		database.MsgchainTypeInstaller,
		database.MsgchainTypePentester,
		database.MsgchainTypeSearcher,
		database.MsgchainTypeEnricher,
		database.MsgchainTypeMemorist:
		return true
	default:
		return false
	}
}

func (fp *flowProvider) restoreChain(
	ctx context.Context,
	taskID, subtaskID *int64,
	optAgentType pconfig.ProviderOptionsType,
	msgChainType database.MsgchainType,
	systemPrompt, humanPrompt string,
	toolSets ...[]llms.Tool,
) (int64, []llms.MessageContent, error) {
	ctx, observation := obs.Observer.NewObservation(ctx)

	var tools []llms.Tool
	if len(toolSets) > 0 {
		tools = toolSets[0]
	}

	freshWorkerChain := fp.cfg != nil && fp.cfg.WorkerFreshChain && isFreshWorkerChainType(msgChainType)
	var (
		msgChain database.Msgchain
		err      error
	)
	if !freshWorkerChain {
		// Get raw chain from DB for observation input
		msgChain, err = fp.db.GetFlowTaskTypeLastMsgChain(ctx, database.GetFlowTaskTypeLastMsgChainParams{
			FlowID: fp.flowID,
			TaskID: database.Int64ToNullInt64(taskID),
			Type:   msgChainType,
		})
	}

	var rawChain []llms.MessageContent
	if err == nil && !isEmptyChain(msgChain.Chain) {
		_ = json.Unmarshal(msgChain.Chain, &rawChain)
	}

	metadata := langfuse.Metadata{
		"msg_chain_type": string(msgChainType),
		"msg_chain_id":   msgChain.ID,
		"agent_type":     string(optAgentType),
	}
	if taskID != nil {
		metadata["task_id"] = *taskID
	}
	if subtaskID != nil {
		metadata["subtask_id"] = *subtaskID
	}

	chainObs := observation.Chain(
		langfuse.WithChainName("restore message chain"),
		langfuse.WithChainInput(rawChain),
		langfuse.WithChainMetadata(metadata),
	)
	ctx, observation = chainObs.Observation(ctx)
	wrapErrorWithEvent := func(msg string, err error) error {
		observation.Event(
			langfuse.WithEventName("error on restoring message chain"),
			langfuse.WithEventInput(rawChain),
			langfuse.WithEventMetadata(metadata),
			langfuse.WithEventStatus(err.Error()),
			langfuse.WithEventLevel(langfuse.ObservationLevelWarning),
		)

		if err != nil {
			logrus.WithContext(ctx).WithError(err).Warn(msg)
			return fmt.Errorf("%s: %w", msg, err)
		}

		logrus.WithContext(ctx).Warn(msg)
		return errors.New(msg)
	}

	var chain []llms.MessageContent
	fallback := func() {
		chain = []llms.MessageContent{
			llms.TextParts(llms.ChatMessageTypeSystem, systemPrompt),
		}
		if humanPrompt != "" {
			chain = append(chain, llms.TextParts(llms.ChatMessageTypeHuman, humanPrompt))
		}
	}

	if err != nil || isEmptyChain(msgChain.Chain) {
		fallback()
	} else {
		err = func() error {
			err = json.Unmarshal(msgChain.Chain, &chain)
			if err != nil {
				return wrapErrorWithEvent("failed to unmarshal msg chain", err)
			}

			ast, err := cast.NewChainAST(chain, true)
			if err != nil {
				return wrapErrorWithEvent("failed to create refiner chain ast", err)
			}

			if len(ast.Sections) == 0 {
				return wrapErrorWithEvent("failed to get sections from refiner chain ast", nil)
			}

			systemMessage := llms.TextParts(llms.ChatMessageTypeSystem, systemPrompt)
			ast.Sections[0].Header.SystemMessage = &systemMessage
			if humanPrompt != "" {
				lastSection := ast.Sections[len(ast.Sections)-1]
				if len(lastSection.Body) == 0 {
					// do not add a new human message if the previous human message is not yet completed
					lastSection.Header.HumanMessage = nil
				} else {
					lastBody := lastSection.Body[len(lastSection.Body)-1]
					if lastBody.Type == cast.RequestResponse && len(lastBody.ToolMessages) == 0 {
						// prevent using incomplete chain without tool call response
						lastSection.Body = lastSection.Body[:len(lastSection.Body)-1]
					}
				}
				ast.AppendHumanMessage(humanPrompt)
			}

			if err := ast.NormalizeToolCallIDs(fp.tcIDTemplate); err != nil {
				return wrapErrorWithEvent("failed to normalize tool call IDs", err)
			}

			ast.SanitizeToolCallArguments()

			if err := ast.ClearReasoning(); err != nil {
				return wrapErrorWithEvent("failed to clear reasoning", err)
			}

			summarizeHandler := fp.GetSummarizeResultHandler(taskID, subtaskID)
			summarizerCfg := csum.SummarizerConfig{
				PreserveLast:   true,
				UseQA:          true,
				SummHumanInQA:  true,
				LastSecBytes:   lastSecBytesAfterRestore,
				MaxBPBytes:     maxBPBytesAfterRestore,
				MaxQASections:  maxQASectionsAfterRestore,
				MaxQABytes:     maxQABytesAfterRestore,
				KeepQASections: keepQASectionsAfterRestore,
			}
			if adaptive, ok := fp.adaptiveSummarizerConfig(
				optAgentType, provider.SystemTextAndToolsBytes(systemPrompt, tools),
			); ok {
				summarizerCfg = adaptive
			}
			summarizer := csum.NewSummarizer(summarizerCfg)

			chain, err = summarizer.SummarizeChain(ctx, summarizeHandler, ast.Messages(), fp.tcIDTemplate)
			if err != nil {
				_ = wrapErrorWithEvent("failed to summarize chain", err) // non critical error, just log it
				chain = ast.Messages()
			}

			return nil
		}()
		if err != nil {
			fallback()
		}
	}

	chainObs.End(
		langfuse.WithChainOutput(chain),
		langfuse.WithChainStatus("success"),
	)

	chainBlob, err := json.Marshal(chain)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to marshal msg chain: %w", err)
	}

	msgChain, err = fp.db.CreateMsgChain(ctx, database.CreateMsgChainParams{
		Type:          msgChainType,
		Model:         fp.Model(optAgentType),
		ModelProvider: string(fp.Type()),
		Chain:         chainBlob,
		FlowID:        fp.flowID,
		TaskID:        database.Int64ToNullInt64(taskID),
		SubtaskID:     database.Int64ToNullInt64(subtaskID),
	})
	if err != nil {
		return 0, nil, fmt.Errorf("failed to create msg chain: %w", err)
	}

	return msgChain.ID, chain, nil
}

// Eliminates code duplication by abstracting database operations on message chains
// optAgentType is used to detect model changes within same provider
func (fp *flowProvider) processChain(
	ctx context.Context,
	optAgentType pconfig.ProviderOptionsType,
	msgChainID int64,
	logger *logrus.Entry,
	transform func([]llms.MessageContent) ([]llms.MessageContent, error),
) error {
	msgChain, err := fp.db.GetMsgChain(ctx, msgChainID)
	if err != nil {
		obs.LogErrorOrCancel(logger, err, "failed to get message chain")
		return fmt.Errorf("failed to get message chain %d: %w", msgChainID, err)
	}

	var chain []llms.MessageContent
	if err := json.Unmarshal(msgChain.Chain, &chain); err != nil {
		obs.LogErrorOrCancel(logger, err, "failed to unmarshal message chain")
		return fmt.Errorf("failed to unmarshal message chain %d: %w", msgChainID, err)
	}

	updatedChain, err := transform(chain)
	if err != nil {
		obs.LogErrorOrCancel(logger, err, "failed to transform chain")
		return fmt.Errorf("failed to transform chain: %w", err)
	}

	// Check if provider or model has changed since chain was created
	currentProvider := string(fp.Type())
	currentModel := fp.Model(optAgentType)
	providerChanged := msgChain.ModelProvider != currentProvider
	modelChanged := msgChain.Model != currentModel

	if providerChanged || modelChanged {
		logger.WithFields(logrus.Fields{
			"old_provider":     msgChain.ModelProvider,
			"new_provider":     currentProvider,
			"old_model":        msgChain.Model,
			"new_model":        currentModel,
			"provider_changed": providerChanged,
			"model_changed":    modelChanged,
		}).Info("provider or model changed, normalizing chain")

		// Normalize chain for new provider/model
		ast, err := cast.NewChainAST(updatedChain, true)
		if err != nil {
			logger.WithError(err).Warn("failed to create chain AST for normalization")
		} else {
			// Normalize tool call IDs to new format
			if err := ast.NormalizeToolCallIDs(fp.tcIDTemplate); err != nil {
				logger.WithError(err).Warn("failed to normalize tool call IDs")
			}

			ast.SanitizeToolCallArguments()

			// Clear provider-specific reasoning signatures
			if err := ast.ClearReasoning(); err != nil {
				logger.WithError(err).Warn("failed to clear reasoning")
			}

			// Check if last message is Human - if not, add continuation message
			messages := ast.Messages()
			if len(messages) > 0 && messages[len(messages)-1].Role != llms.ChatMessageTypeHuman {
				ast.AppendHumanMessage(ChainContinuationMessage)
				logger.Debug("added continuation human message after provider switch")
			}

			updatedChain = ast.Messages()
		}
	}

	chainBlob, err := json.Marshal(updatedChain)
	if err != nil {
		obs.LogErrorOrCancel(logger, err, "failed to marshal updated chain")
		return fmt.Errorf("failed to marshal updated chain %d: %w", msgChainID, err)
	}

	_, err = fp.db.UpdateMsgChain(ctx, database.UpdateMsgChainParams{
		Chain:           chainBlob,
		DurationSeconds: 0.0,
		Model:           currentModel,
		ModelProvider:   currentProvider,
		ID:              msgChainID,
	})
	if err != nil {
		obs.LogErrorOrCancel(logger, err, "failed to update message chain")
		return fmt.Errorf("failed to update message chain %d: %w", msgChainID, err)
	}

	return nil
}

func (fp *flowProvider) prepareExecutionContext(ctx context.Context, taskID, subtaskID int64) (string, error) {
	ctx, observation := obs.Observer.NewObservation(ctx)
	evaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("prepare execution context"),
		langfuse.WithEvaluatorInput(map[string]any{
			"task_id":    taskID,
			"subtask_id": subtaskID,
			"flow_id":    fp.flowID,
		}),
	)
	ctx, _ = evaluator.Observation(ctx)

	tasksInfo, err := fp.getTasksInfo(ctx, taskID)
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to get tasks info", err)
	}

	subtasksInfo := fp.getSubtasksInfo(taskID, tasksInfo.Subtasks)
	if subtasksInfo.Subtask == nil {
		subtasks := make([]database.Subtask, 0, len(subtasksInfo.Planned)+len(subtasksInfo.Completed))
		subtasks = append(subtasks, subtasksInfo.Planned...)
		subtasks = append(subtasks, subtasksInfo.Completed...)
		slices.SortFunc(subtasks, func(a, b database.Subtask) int {
			return int(a.ID - b.ID)
		})

		for i, subtask := range subtasks {
			if subtask.ID == subtaskID {
				subtasksInfo.Subtask = &subtask
				subtasksInfo.Planned = subtasks[i+1:]
				subtasksInfo.Completed = subtasks[:i]
				break
			}
		}
	}

	executionContextRaw, err := fp.prompter.RenderTemplate(templates.PromptTypeFullExecutionContext, map[string]any{
		"Task":              tasksInfo.Task,
		"Tasks":             tasksInfo.Tasks,
		"CompletedSubtasks": subtasksInfo.Completed,
		"Subtask":           subtasksInfo.Subtask,
		"PlannedSubtasks":   subtasksInfo.Planned,
	})
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to render execution context", err)
	}

	summarizeHandler := fp.GetSummarizeResultHandler(&taskID, &subtaskID)
	executionContext, err := summarizeHandler(ctx, executionContextRaw)
	if err != nil {
		return "", wrapErrorEndEvaluatorSpan(ctx, evaluator, "failed to summarize execution context", err)
	}
	if subtasksInfo.Subtask != nil {
		executionContext = subtaskWorkOrderBlock(executionContext, *subtasksInfo.Subtask)
	}

	evaluator.End(
		langfuse.WithEvaluatorOutput(executionContext),
		langfuse.WithEvaluatorStatus("success"),
		langfuse.WithEvaluatorLevel(langfuse.ObservationLevelDebug),
	)

	return executionContext, nil
}

func (fp *flowProvider) flowBoard() *flowBlackboard {
	fp.blackboardOnce.Do(func() { fp.blackboard = newFlowBlackboard() })

	return fp.blackboard
}

func (fp *flowProvider) withBlackboardContext(executionContext string) string {
	board := fp.flowBoard().Summary(blackboardDefaultBytes)
	if board == "" {
		return executionContext
	}

	return strings.TrimRight(executionContext, "\n") + "\n\n" + board
}

func (fp *flowProvider) getExecutionContext(ctx context.Context, taskID, subtaskID *int64) (string, error) {
	var (
		executionContext string
		err              error
	)
	switch {
	case taskID != nil && subtaskID != nil:
		executionContext, err = fp.getExecutionContextBySubtask(ctx, *taskID, *subtaskID)
	case taskID != nil:
		executionContext, err = fp.getExecutionContextByTask(ctx, *taskID)
	default:
		executionContext, err = fp.getExecutionContextByFlow(ctx)
	}
	if err != nil {
		return "", err
	}

	return fp.withBlackboardContext(executionContext), nil
}

func (fp *flowProvider) getExecutionContextBySubtask(ctx context.Context, taskID, subtaskID int64) (string, error) {
	subtask, err := fp.db.GetSubtask(ctx, subtaskID)
	if err == nil && subtask.TaskID == taskID && subtask.Context != "" {
		return subtaskWorkOrderBlock(subtask.Context, subtask), nil
	}

	return fp.getExecutionContextByTask(ctx, taskID)
}

func (fp *flowProvider) getExecutionContextByTask(ctx context.Context, taskID int64) (string, error) {
	tasksInfo, err := fp.getTasksInfo(ctx, taskID)
	if err != nil {
		return fp.getExecutionContextByFlow(ctx)
	}

	subtasksInfo := fp.getSubtasksInfo(taskID, tasksInfo.Subtasks)
	executionContext, err := fp.prompter.RenderTemplate(templates.PromptTypeShortExecutionContext, map[string]any{
		"Task":              tasksInfo.Task,
		"Tasks":             tasksInfo.Tasks,
		"CompletedSubtasks": subtasksInfo.Completed,
		"Subtask":           subtasksInfo.Subtask,
		"SubtaskWorkOrder":  subtaskWorkOrderFor(subtasksInfo.Subtask),
		"PlannedSubtasks":   subtasksInfo.Planned,
	})
	if err != nil {
		return fp.getExecutionContextByFlow(ctx)
	}

	return executionContext, nil
}

func (fp *flowProvider) getExecutionContextByFlow(ctx context.Context) (string, error) {
	tasks, err := fp.db.GetFlowTasks(ctx, fp.flowID)
	if err != nil {
		return "", fmt.Errorf("failed to get flow tasks: %w", err)
	}

	if len(tasks) == 0 {
		return "flow has no tasks, it's using in assistant mode", nil
	}

	subtasks, err := fp.db.GetFlowSubtasks(ctx, fp.flowID)
	if err != nil {
		return "", fmt.Errorf("failed to get flow subtasks: %w", err)
	}

	for tid := len(tasks) - 1; tid >= 0; tid-- {
		taskID := tasks[tid].ID

		subtasksInfo := fp.getSubtasksInfo(taskID, subtasks)
		executionContext, err := fp.prompter.RenderTemplate(templates.PromptTypeShortExecutionContext, map[string]any{
			"Task":              tasks[tid],
			"Tasks":             tasks,
			"CompletedSubtasks": subtasksInfo.Completed,
			"Subtask":           subtasksInfo.Subtask,
			"SubtaskWorkOrder":  subtaskWorkOrderFor(subtasksInfo.Subtask),
			"PlannedSubtasks":   subtasksInfo.Planned,
		})
		if err != nil {
			continue
		}

		return executionContext, nil
	}

	subtasksInfo := fp.getSubtasksInfo(0, subtasks)
	executionContext, err := fp.prompter.RenderTemplate(templates.PromptTypeShortExecutionContext, map[string]any{
		"Tasks":             tasks,
		"CompletedSubtasks": subtasksInfo.Completed,
		"Subtask":           subtasksInfo.Subtask,
		"SubtaskWorkOrder":  subtaskWorkOrderFor(subtasksInfo.Subtask),
		"PlannedSubtasks":   subtasksInfo.Planned,
	})
	if err != nil {
		return "", fmt.Errorf("failed to render execution context: %w", err)
	}

	return executionContext, nil
}

func (fp *flowProvider) subtasksToMarkdown(subtasks []tools.SubtaskInfo) string {
	var buffer strings.Builder
	for sid, subtask := range subtasks {
		fmt.Fprintf(&buffer, "# Subtask %d\n\n", sid+1)
		fmt.Fprintf(&buffer, "## %s\n\n%s\n\n", subtask.Title, subtask.Description)
		if meta := subtaskMetadataLine(subtask); meta != "" {
			fmt.Fprintf(&buffer, "%s\n\n", meta)
		}
	}

	return buffer.String()
}

// subtaskMetadataLine renders the optional plan metadata (type, evidence,
// budget) as a single markdown line, or an empty string when none is set.
func subtaskMetadataLine(subtask tools.SubtaskInfo) string {
	var parts []string
	subtaskType := tools.NormalizeSubtaskMetadata(subtask.Type)
	if subtaskType != "" {
		parts = append(parts, "Type: "+subtaskType)
	}
	if len(subtask.Evidence) > 0 {
		parts = append(parts, "Evidence: "+strings.Join(subtask.Evidence, ", "))
	}
	if budget := effectiveSubtaskBudgetSecondsForInfo(subtask); budget > 0 {
		label := fmt.Sprintf("Budget: %ds", budget)
		if subtask.BudgetSeconds <= 0 {
			label += " (default)"
		}
		parts = append(parts, label)
	}
	if unblocks := tools.NormalizeSubtaskMetadata(strings.TrimSpace(subtask.Unblocks)); unblocks != "" {
		parts = append(parts, "Unblocks: "+unblocks)
	}
	if recommended := tools.RecommendedToolsLine(subtaskType); recommended != "" {
		parts = append(parts, "Recommended tools: "+recommended)
	}
	if len(parts) == 0 {
		return ""
	}

	return "*" + strings.Join(parts, " · ") + "*"
}

// logUnknownSubtaskMetadata records plan metadata that is outside the reference
// vocabulary. It is never an error; the value is kept verbatim and the UI shows
// a neutral badge, but a log line makes the drift visible.
func logUnknownSubtaskMetadata(logger *logrus.Entry, subtasks []tools.SubtaskInfo) {
	for _, st := range subtasks {
		unknownType, unknownEvidence := tools.UnknownSubtaskMetadata(st.Type, st.Evidence)
		if unknownType == "" && len(unknownEvidence) == 0 {
			continue
		}
		logger.WithFields(logrus.Fields{
			"subtask_title":    st.Title,
			"unknown_type":     unknownType,
			"unknown_evidence": unknownEvidence,
		}).Warn("subtask plan carries metadata outside the reference vocabulary")
	}
}

func (fp *flowProvider) getContainerPortsDescription() string {
	ports := docker.GetPrimaryContainerPorts(fp.cfg.WorkerPortsBase(), fp.flowID)
	var buffer strings.Builder

	buffer.WriteString("**OOB Attack Infrastructure:**\n\n")

	// Host network mode: container has direct access to host network interfaces
	if fp.cfg.WorkerNetwork() == "host" {
		buffer.WriteString("This container uses **host network mode** with direct access to host network interfaces.\n\n")
		buffer.WriteString("**MANDATORY PORTS - YOU MUST USE ONLY THESE:**\n\n")

		for _, port := range ports {
			fmt.Fprintf(&buffer, "- Port %d/tcp (REQUIRED)\n", port)
		}

		buffer.WriteString("\n**Network Access:**\n")
		buffer.WriteString("- Direct access to all host network interfaces\n")
		buffer.WriteString("- No port forwarding - services bind directly to host ports\n")
		buffer.WriteString("- **CRITICAL**: DO NOT use any other ports - this may interfere with other running applications on the host system\n")
		buffer.WriteString("- Using non-allocated ports could cause conflicts with system services and impact host stability\n")
		buffer.WriteString("- All host network interfaces are accessible for binding\n\n")

		buffer.WriteString("**Usage for OOB Attacks:**\n")
		if fp.cfg.WorkerPublicIP() == "0.0.0.0" {
			buffer.WriteString("To determine the public IP for callbacks:\n")
			buffer.WriteString("1. Discover your public IP: `curl -s https://api.ipify.org` or `curl -s ipinfo.io/ip`\n")
			buffer.WriteString("2. Use discovered IP in exploit payloads for callbacks\n")
			buffer.WriteString("3. Listen on allocated ports (shown above) to receive connections\n\n")
			buffer.WriteString("**Important:** Check Task.Input - user may have specified the public IP to use.\n")
		} else {
			fmt.Fprintf(&buffer, "Your external IP is: **%s**\n\n", fp.cfg.WorkerPublicIP())
			buffer.WriteString("Use this IP in exploit payloads requiring callbacks (DNS exfiltration, reverse shells, XXE OOB, SSRF verification, etc.)\n")
			buffer.WriteString("Listen on the allocated ports above to receive incoming connections.\n")
		}
	} else {
		// Bridge network mode: traditional port forwarding
		buffer.WriteString("**MANDATORY FORWARDED PORTS - YOU MUST USE ONLY THESE:**\n\n")

		for _, port := range ports {
			fmt.Fprintf(&buffer, "- Port %d/tcp (container) → %s:%d (external)\n", port, fp.cfg.WorkerPublicIP(), port)
		}

		buffer.WriteString("\n**Port Usage Rules:**\n")
		buffer.WriteString("- **YOU MUST use ONLY the ports listed above** for all listeners and reverse connections\n")
		buffer.WriteString("- **CRITICAL**: Any reverse connections (shells, callbacks) will FAIL on other ports - only allocated ports are forwarded\n")
		buffer.WriteString("- Standard ports like 4444, 8080, 9001 are NOT forwarded and will NOT work\n")
		fmt.Fprintf(&buffer, "- Example: For Metasploit reverse shell, use LPORT=%d (not 4444)\n\n", ports[0])

		buffer.WriteString("**Usage for OOB Attacks:**\n")

		if fp.cfg.WorkerPublicIP() == "0.0.0.0" {
			buffer.WriteString("The bind IP is 0.0.0.0 (all interfaces). To receive external callbacks:\n")
			buffer.WriteString("1. Discover your public IP: `curl -s https://api.ipify.org` or `curl -s ipinfo.io/ip`\n")
			buffer.WriteString("2. Use discovered IP in exploit payloads for callbacks\n")
			buffer.WriteString("3. Listen on container ports (shown above) to receive connections\n\n")
			buffer.WriteString("**Important:** Check Task.Input - user may have specified the public IP to use.\n")
		} else {
			fmt.Fprintf(&buffer, "Your external IP is: %s\n", fp.cfg.WorkerPublicIP())
			buffer.WriteString("Use this IP in exploit payloads requiring callbacks (DNS exfiltration, reverse shells, XXE OOB, SSRF verification, etc.)\n")
			buffer.WriteString("Listen on the container ports above to receive incoming connections.\n")
		}
	}

	return buffer.String()
}

func getCurrentTime() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

func isEmptyChain(msgChain json.RawMessage) bool {
	var msgList []llms.MessageContent

	if err := json.Unmarshal(msgChain, &msgList); err != nil {
		return true
	}

	return len(msgList) == 0
}

func getToolCallMessage(toolCall *llms.FunctionCall) map[string]string {
	var msg dummyMessage

	if toolCall == nil {
		return nil
	}

	if err := json.Unmarshal(json.RawMessage(toolCall.Arguments), &msg); err != nil {
		return nil
	}

	return map[string]string{
		"name": toolCall.Name,
		"msg":  msg.Message,
	}
}

// progressWatchdog detects a chain that is busy locally without advancing the
// engagement. It never stops a chain by itself: it injects a targeted nudge,
// then asks the adviser. Only two consecutive ABORT verdicts, through the
// closure detector, can force a graceful shutdown.
type watchdogAction int

const (
	watchdogContinue watchdogAction = iota
	watchdogNudge
	watchdogAdvisory
	watchdogDeadEnd
)

const (
	watchdogMaxNudges             = 3
	watchdogMaxAdvisories         = 3
	watchdogMaxExtensions         = 1
	watchdogMaxPollingStreak      = 8
	watchdogCrackingPollNudge     = 4
	watchdogCrackingPollAdvisory  = 8
	watchdogCrackingPollDeadEnd   = 12
	watchdogMaxWeakProgressRearms = 3
)

// Access-without-flag recap: once an access (a shell identity fact, a credential
// or a session) is observed, the subtask gets this many calls or this much time
// to produce an objective proof (a flag) before one recap advisory is raised.
const (
	watchdogAccessLoopCalls    = 60
	watchdogAccessLoopDuration = 20 * time.Minute
)

// Evidence cadence thresholds (P4.1): a target-facing subtask that produces no
// new evidence nor new target fact for this many tool calls is nudged, then
// asked to the adviser, then closed as a dead end. Real evidence or a new target
// fact resets the counter; there is no hard cap while evidence keeps arriving.
const (
	watchdogEvidenceNudgeCalls    = 30
	watchdogEvidenceAdvisoryCalls = 60
	watchdogEvidenceDeadEndCalls  = 90
)

// adviserRabbitHoleNegations are phrases that negate a rabbit-hole verdict; they
// are stripped before the positive signals are matched so "not a rabbit hole"
// never closes a subtask.
var adviserRabbitHoleNegations = []string{
	"not a rabbit hole", "not in a rabbit hole", "isn't a rabbit hole", "is not a rabbit hole",
	"no rabbit hole", "not a dead end", "not a dead-end", "not a deadend",
}

// adviserRabbitHoleSignals are the positive phrases that mark an adviser answer
// as declaring the current approach a dead end with no new hypothesis (P4.2).
var adviserRabbitHoleSignals = []string{
	"rabbit hole", "rabbit_hole", "rabbit-hole",
	"no new hypothesis", "no new approach", "no new idea", "no new avenue", "no new path",
	"same hypothesis", "same approach", "dead end", "dead-end", "deadend",
	"pas de nouvelle hypoth\u00e8se", "pas de nouvelle hypothese", "cul-de-sac",
}

// adviserSignalsRabbitHole reports whether an adviser answer declares the current
// approach a rabbit hole / dead end without a new hypothesis. Such an answer must
// not grant an extension and instead closes the subtask gracefully.
func adviserSignalsRabbitHole(answer string) bool {
	lower := strings.ToLower(answer)
	if lower == "" {
		return false
	}
	for _, neg := range adviserRabbitHoleNegations {
		lower = strings.ReplaceAll(lower, neg, "")
	}
	for _, sig := range adviserRabbitHoleSignals {
		if strings.Contains(lower, sig) {
			return true
		}
	}

	return false
}

var (
	watchdogIPv4Re      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	watchdogURLHostRe   = regexp.MustCompile(`(?i)https?://([a-z0-9][a-z0-9.-]*\.[a-z]{2,})`)
	watchdogHostRe      = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:htb|local|lan|internal|corp|cloud|com|net|org|io|fr|eu)\b`)
	watchdogLocalPathRe = regexp.MustCompile(`(?:/work/[^\s"']+|[A-Za-z0-9_./-]+\.(?:py|sh|md|json|txt|tex|log|yaml|yml|toml))`)
	// watchdogPollingCommandRe matches the local commands an agent legitimately
	// runs while a detached scan finishes: process/PID checks and output polling.
	watchdogPollingCommandRe = regexp.MustCompile(`(?i)(?:^|[|&;]\s*)(?:tail|ps|pgrep|pstree|jobs|wait|sleep|watch)(?:\s|$)|kill\s+-0\b|/proc/[0-9]+/`)
	// watchdogCrackingPollRe matches commands that only poll a cracking job:
	// showing a crack, reading the potfile, checking the cracker process or its
	// log. Unlike the anchored generic polling regex it also matches when the
	// command is wrapped (for example inside a remote command helper).
	watchdogCrackingPollRe = regexp.MustCompile(`(?i)(?:\bhashcat\b[^\n]*(?:--show\b|--status\b|--left\b))|(?:\bjohn\b[^\n]*--show\b)|(?:\b(?:cat|grep|head|tail|less|wc|ls)\b[^\n]*(?:potfile\b|\.pot\b|(?:hashcat|john)[^\n]*\.log\b))|(?:\b(?:pgrep|ps|pstree|watch|sleep|kill\s+-0|tail)\b[^\n]*\b(?:hashcat|john)\b)|(?:\b(?:hashcat|john)\b[^\n]*\b(?:pgrep|ps|pstree|watch|sleep|tail)\b)`)
	// watchdogCrackingLaunchRe matches a real cracker invocation (hash type,
	// attack mode, benchmark, wordlist) so a launch piped to `tail` or preceded
	// by a `ps` is not misclassified as polling (Codify 273, campagne 74).
	watchdogCrackingLaunchRe = regexp.MustCompile(`(?i)(?:\bhashcat\b[^\n]*(?:\s-m\s|\s-m[0-9]|\s--hash-type\b|\s-a\s|\s--attack-mode\b|\s-b\b|\s--benchmark\b))|(?:\bjohn\b[^\n]*(?:--wordlist\b|\s-w\s|\s-w=))`)
	// watchdogCrackingPollFlagsRe lists the read-only flags that always keep a
	// hashcat/john call in the polling category.
	watchdogCrackingPollFlagsRe = regexp.MustCompile(`(?i)(?:--show\b|--status\b|--left\b|--keyspace\b|--total-candidates\b|--restore\b|--version\b|--help\b|\s-I\b)`)
	// watchdogCredentialAttackRe matches command lines that run a
	// credential-attack or password-cracking tool. Content-discovery wordlist
	// tools (ffuf, gobuster, wfuzz) and plain -w flags are deliberately excluded:
	// they are discovery, not credential attacks.
	watchdogCredentialAttackRe = regexp.MustCompile(`(?i)\b(hydra|medusa|ncrack|crowbar|patator|hashcat|john|flask-unsign|kerbrute)\b`)
)

var watchdogNetworkTools = map[string]struct{}{
	"curl": {}, "wget": {}, "nmap": {}, "nc": {}, "ncat": {}, "netcat": {},
	"ssh": {}, "scp": {}, "sftp": {}, "ffuf": {}, "gobuster": {}, "feroxbuster": {},
	"httpx": {}, "whatweb": {}, "nikto": {}, "sqlmap": {}, "hydra": {}, "wpscan": {},
	"dig": {}, "host": {}, "ping": {}, "nslookup": {}, "smbclient": {}, "impacket": {},
	"netexec": {}, "nxc": {}, "crackmapexec": {}, "evil-winrm": {}, "sshpass": {},
	"python3": {}, "python": {}, "ruby": {}, "perl": {}, "node": {}, "php": {},
	"bash": {}, "sh": {}, "zsh": {},
}

// progressWatchdog is the single progress observer of a subtask. It merges the
// former execution monitor (same tool repeated) and progress watchdog
// (no interaction with the target, local repetition, budget) into one state,
// persisted per subtask across chains. It never stops a chain by itself: it
// nudges, then asks the adviser. Only two consecutive ABORT verdicts, through
// the closure detector, can force a graceful shutdown.
type progressWatchdog struct {
	enabled        bool
	adviserEnabled bool
	title          string
	subtaskType    string
	targets        []string
	stallCalls     int
	repeatLimit    int
	budgetFactor   int
	budgetSeconds  int
	anchor         time.Time

	// callCap is the tool-call limit of the chain currently observing this
	// subtask. The stall threshold is clamped to it so a threshold above the
	// chain cap stays reachable. Per chain, restored when a nested chain returns.
	callCap int
	// sameToolLimit (from the execution monitor config) triggers a review when
	// the same tool repeats without target progress.
	sameToolLimit int
	// credentialAttackLimit triggers a pivot nudge after this many consecutive
	// credential-attack tool calls; 0 disables the detector.
	credentialAttackLimit int

	callsTotal            int
	callsSinceContact     int
	stallWindows          int
	requiredStallWindows  int
	nudges                int
	advisories            int
	extensions            int
	pollingStreak         int
	crackingPollCount     int
	crackingPollStage     int
	deadEndPending        bool
	deadEndSealed         bool
	toolCounts            map[string]int
	lastPath              string
	pathRepeats           int
	lastToolName          string
	sameToolCount         int
	lastOutputFingerprint string
	lastTriggerCalls      int
	lastTriggerPath       string
	lastTriggerRepeats    int
	lastTriggerReason     string
	budgetFired           bool
	contactSeen           bool
	credentialAttackCount int

	// Evidence-driven progress (P4.1): callsSinceEvidence counts observed tool
	// calls since the last real evidence or new target fact. Plain target contact
	// and generic output/artifact no longer re-arm the escalation budget.
	callsSinceEvidence      int
	evidenceTotal           int
	evidenceSinceTrigger    bool
	triggerHadEvidence      bool
	lastEvidenceFingerprint string
	seenFacts               map[string]struct{}
	// P4.22: one-shot session-capability reminder, triggered by the first
	// credential or session evidence observed on the subtask.
	capabilityHintPending bool
	capabilityHintSent    bool
	// Evidence cadence thresholds, from PROGRESS_EVIDENCE_* (defaults 30/60/90).
	evidenceNudgeCalls    int
	evidenceAdvisoryCalls int
	evidenceDeadEndCalls  int
	// Weak (interactive session) progress re-arms are bounded so a long
	// interactive loop still reaches the evidence escalation cadence.
	weakProgressRearms int
	weakProgressTotal  int
	// Access-without-flag recap: once an access is observed, callsSinceAccess
	// counts observed calls until an objective proof (flag) appears; a single
	// recap advisory is raised past the threshold. markProgress never resets these.
	accessObserved         bool
	accessAt               time.Time
	callsSinceAccess       int
	accessFlagSeen         bool
	accessLoopAdvisorySent bool
}

// extractTargets pulls IPv4 addresses, URL hosts and known hostnames out of the
// plan texts. Loopback and unspecified addresses are ignored: they are never a
// live engagement target.
func extractTargets(texts ...string) []string {
	seen := map[string]struct{}{}
	var out []string

	add := func(value string) {
		value = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
		if value == "" || strings.HasPrefix(value, "127.") || value == "0.0.0.0" || value == "localhost" || value == "::1" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}

	for _, text := range texts {
		for _, value := range watchdogIPv4Re.FindAllString(text, -1) {
			add(value)
		}
		for _, match := range watchdogURLHostRe.FindAllStringSubmatch(text, -1) {
			if len(match) > 1 {
				add(match[1])
			}
		}
		for _, value := range watchdogHostRe.FindAllString(text, -1) {
			add(value)
		}
	}

	return out
}

// toolArgsText returns the actionable text of a tool call: the terminal command,
// the browser URL or the file path. Falling back to the raw JSON is safe: the
// target matcher still requires a network tool invocation.
func toolArgsText(args []byte) string {
	var payload struct {
		Input string `json:"input"`
		URL   string `json:"url"`
		Path  string `json:"path"`
	}
	if err := json.Unmarshal(args, &payload); err == nil {
		switch {
		case payload.Input != "":
			return payload.Input
		case payload.URL != "":
			return payload.URL
		case payload.Path != "":
			return payload.Path
		}
	}

	return string(args)
}

// toolTouchesTarget only observes tools that act on the target. Delegations and
// meta tools never count, even when their text cites the target. A terminal
// command counts only when a network tool and a declared target appear on the
// same line; heredoc bodies are skipped so writing a local script is not a probe.
func toolTouchesTarget(name string, args []byte, targets []string) bool {
	if len(targets) == 0 {
		return false
	}

	switch name {
	case tools.TerminalToolName:
		for _, line := range strings.Split(toolArgsText(args), "\n") {
			if watchdogLineTouchesTarget(line, targets) {
				return true
			}
		}

		return false
	case tools.BrowserToolName:
		u, err := url.Parse(strings.TrimSpace(toolArgsText(args)))
		if err != nil || u.Hostname() == "" {
			return false
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		for _, target := range targets {
			if host == target || strings.HasSuffix(host, "."+target) {
				return true
			}
		}

		return false
	default:
		return false
	}
}

func watchdogLineTouchesTarget(line string, targets []string) bool {
	if strings.Contains(line, "<<") || !lineHasNetworkTool(line) {
		return false
	}
	lower := strings.ToLower(line)
	for _, target := range targets {
		if strings.Contains(lower, target) {
			return true
		}
	}

	return false
}

func lineHasNetworkTool(line string) bool {
	fields := strings.FieldsFunc(line, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == '/')
	})
	for _, field := range fields {
		if _, ok := watchdogNetworkTools[path.Base(strings.ToLower(field))]; ok {
			return true
		}
	}

	return false
}

// localArtifactPath returns the local work artifact a terminal or file call
// touches, preferring a /work file with a work extension over a directory.
func localArtifactPath(name string, args []byte) string {
	switch name {
	case tools.TerminalToolName, tools.FileToolName:
	default:
		return ""
	}

	matches := watchdogLocalPathRe.FindAllString(toolArgsText(args), -1)
	for _, match := range matches {
		if strings.HasPrefix(match, "/work/") && hasWorkExtension(match) {
			return match
		}
	}
	for _, match := range matches {
		if hasWorkExtension(match) {
			return path.Base(match)
		}
	}
	for _, match := range matches {
		if strings.HasPrefix(match, "/work/") {
			return match
		}
	}

	return ""
}

func hasWorkExtension(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".py", ".sh", ".md", ".json", ".txt", ".tex", ".log", ".yaml", ".yml", ".toml":
		return true
	default:
		return false
	}
}

func subtaskExpectsTarget(subtaskType string, targets []string) bool {
	if len(targets) == 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(subtaskType)) {
	case "setup", "reporting", "coding":
		return false
	default:
		return true
	}
}

// clampWatchdogStall keeps a stall threshold reachable inside the chain call
// limit: a threshold above the cap would never fire, which left the watchdog
// effectively dead on limited chains (default 40 above the 20-call cap).
func clampWatchdogStall(threshold, maxCalls int) int {
	if maxCalls <= 0 || threshold <= 0 || threshold <= maxCalls {
		return threshold
	}

	return max(2, maxCalls/2)
}

func stallThreshold(subtaskType string, base int) int {
	if base <= 0 {
		base = 40
	}
	switch strings.ToLower(strings.TrimSpace(subtaskType)) {
	case "exploitation", "credential-access", "privilege-escalation", "collection", "exfiltration":
		return base * 2
	default:
		return base
	}
}

// expectsTarget reports whether the subtask is expected to interact with a
// declared target. Setup, coding and reporting subtasks (or plans with no
// extractable target) progress through new artifacts/outputs instead.
func (w *progressWatchdog) expectsTarget() bool {
	return subtaskExpectsTarget(w.subtaskType, w.targets)
}

// requiredStallWindowsCount returns how many consecutive stall windows must be
// observed before the watchdog nudges. Zero (struct literal in tests) keeps the
// historical one-window behaviour; production sets it from PROGRESS_STALL_WINDOWS.
func (w *progressWatchdog) requiredStallWindowsCount() int {
	if w.requiredStallWindows <= 0 {
		return 1
	}

	return w.requiredStallWindows
}

// isPollingCommand reports whether a terminal call only checks a background job
// or one of its output files. Such calls still count in the stall window (the
// agent is not on the target) but must not trigger local_repeat or same_tool:
// polling a detached scan is legitimate work.
func isPollingCommand(name string, args []byte) bool {
	if name != tools.TerminalToolName {
		return false
	}
	if watchdogPollingCommandRe.MatchString(toolArgsText(args)) {
		return true
	}
	p := localArtifactPath(name, args)
	switch strings.ToLower(path.Ext(p)) {
	case ".log", ".out":
		return true
	default:
		return false
	}
}

// isCrackingPollCommand reports whether a terminal call only polls a running
// cracking job: showing cracks, reading the potfile or checking the cracker
// process/log. The harness injects the result when the background job ends, so
// repeated polling is a bounded detour, not progress.
func isCrackingPollCommand(name string, args []byte) bool {
	if name != tools.TerminalToolName {
		return false
	}

	text := toolArgsText(args)
	if watchdogCrackingLaunchRe.MatchString(text) && !watchdogCrackingPollFlagsRe.MatchString(text) {
		return false
	}
	return watchdogCrackingPollRe.MatchString(text)
}

// isCredentialAttackCommand reports whether a terminal call runs a
// credential-attack or password-cracking tool. Such calls count toward a
// streak that pushes the agent to pivot to discovery instead of brute-forcing.
func isCredentialAttackCommand(name string, args []byte) bool {
	if name != tools.TerminalToolName {
		return false
	}

	return watchdogCredentialAttackRe.MatchString(toolArgsText(args))
}

// observe records one tool call and reports the action the harness must take.
// It performs no I/O and never returns an error: the observer is fail-open.
//
// Plain target contact resets only the local no-contact window and same-tool
// streak. It is not new evidence (P4.1): the escalation budget and the evidence
// counter keep running so an unproductive target loop is still caught by
// evidenceEscalation. observeEvidence clears the counter when real evidence or
// a new target fact arrives.
func (w *progressWatchdog) observe(name string, args []byte, now time.Time) watchdogAction {
	if w == nil || !w.enabled {
		return watchdogContinue
	}

	w.callsTotal++
	if w.toolCounts == nil {
		w.toolCounts = map[string]int{}
	}
	w.toolCounts[name]++

	crackingPoll := isCrackingPollCommand(name, args)
	polling := isPollingCommand(name, args) || crackingPoll
	if polling {
		w.pollingStreak++
	} else {
		w.pollingStreak = 0
	}
	// A polled background job is legitimate work only up to a bounded streak.
	// Past the threshold the call is treated like any other work so a job that
	// keeps being polled without ever finishing still counts toward the stall.
	effectivePolling := polling && w.pollingStreak <= watchdogMaxPollingStreak
	pollingOverrun := polling && !effectivePolling
	if effectivePolling {
		w.sameToolCount = 0
	} else if name == w.lastToolName {
		w.sameToolCount++
	} else {
		w.lastToolName = name
		w.sameToolCount = 1
	}

	credentialAttack := isCredentialAttackCommand(name, args) && !crackingPoll
	if credentialAttack {
		w.credentialAttackCount++
		// A new cracking launch starts a fresh polling budget for this job.
		w.crackingPollCount = 0
		w.crackingPollStage = 0
	}
	if crackingPoll {
		w.crackingPollCount++
		if action, ok := w.crackingPollEscalation(); ok {
			return action
		}
	}

	touchTarget := !credentialAttack && !crackingPoll && toolTouchesTarget(name, args, w.targets)
	if touchTarget {
		w.contactSeen = true
		w.lastPath = ""
	}

	expectsTarget := w.expectsTarget()

	newArtifact := false
	if !touchTarget && !effectivePolling {
		if p := localArtifactPath(name, args); p != "" {
			if p == w.lastPath {
				w.pathRepeats++
			} else {
				w.lastPath = p
				w.pathRepeats = 1
				// A polled job past its streak is not a fresh artifact: it must keep
				// counting toward the stall instead of re-arming progress.
				if !pollingOverrun {
					newArtifact = true
				}
			}
		}
	}

	// P4.1: every observed call is evidence-free until observeEvidence clears it.
	w.callsSinceEvidence++
	// Access-without-flag recap: count calls since an access was observed until an
	// objective proof (flag) appears. markProgress never resets this counter.
	if w.accessObserved && !w.accessFlagSeen {
		w.callsSinceAccess++
	}

	if !expectsTarget {
		if newArtifact {
			// For subtasks with no target interaction (setup/coding/reporting) a new
			// local artifact is the deterministic progress signal.
			w.markProgress()
			w.pathRepeats = 1
		} else {
			w.callsSinceContact++
		}
	} else if touchTarget {
		// Contact resets only the local no-contact window and the same-tool
		// streak; the escalation budget is reset by evidence, not by contact.
		w.callsSinceContact = 0
		w.stallWindows = 0
		w.sameToolCount = 0
	} else {
		w.callsSinceContact++
	}

	if !w.budgetFired && w.budgetSeconds > 0 && w.budgetFactor > 0 && !w.anchor.IsZero() {
		if now.Sub(w.anchor) > time.Duration(w.budgetFactor*w.budgetSeconds)*time.Second {
			w.budgetFired = true
			w.lastTriggerReason = "budget"

			return w.nextAction()
		}
	}

	if w.credentialAttackLimit > 0 && w.credentialAttackCount >= w.credentialAttackLimit {
		w.lastTriggerReason = "credential_attack"

		return w.nextAction()
	}

	// Access-without-flag recap is checked before the generic evidence cadence so
	// the access-specific advisory is not pre-empted by the no_evidence advisory
	// at the same call threshold.
	if action := w.accessEscalation(now); action != watchdogContinue {
		return action
	}

	if expectsTarget {
		if action := w.evidenceEscalation(); action != watchdogContinue {
			return action
		}
	}

	if w.callsSinceContact >= clampWatchdogStall(w.stallCalls, w.callCap) {
		w.stallWindows++
		if w.stallWindows < w.requiredStallWindowsCount() {
			w.callsSinceContact = 0

			return watchdogContinue
		}
		if pollingOverrun {
			w.lastTriggerReason = "polling"
		} else {
			w.lastTriggerReason = "stall"
		}

		return w.nextAction()
	}

	if !effectivePolling && w.lastPath != "" && w.pathRepeats >= w.repeatLimit {
		w.lastTriggerReason = "local_repeat"

		return w.nextAction()
	}

	if w.sameToolLimit > 0 && w.sameToolCount >= w.sameToolLimit && w.callsSinceContact >= w.sameToolLimit {
		w.lastTriggerReason = "same_tool"

		return w.nextAction()
	}

	return watchdogContinue
}

// observeEvidence applies the deterministic progress classification (P4.1) to the
// watchdog. Only a structured evidence/credential signal with a new fingerprint
// or a genuinely new target fact (uid, host/port, service, secret, flag) re-arms
// the progress window. Generic output and artifact stay telemetry. Returns true
// when the call carried new evidence.
func (w *progressWatchdog) observeEvidence(signal subtaskProgressSignal, result string) bool {
	if w == nil || !w.enabled {
		return false
	}

	strongFresh := false
	weakFresh := false
	weakFingerprint := ""
	credentialFresh := false
	switch signal.Kind {
	case progressSignalKindEvidence, progressSignalKindCredential:
		// P4.18: only a positive, actionable evidence class re-arms. Negative and
		// generic classes (negative-result, recon-probe-output, command output,
		// report, ...) stay telemetry and never reset the evidence counter.
		if signal.Fingerprint != "" && signal.Fingerprint != w.lastEvidenceFingerprint && isProgressEvidenceClass(signal.Class) {
			if isWeakProgressEvidenceClass(signal.Class) {
				weakFresh = true
				weakFingerprint = signal.Fingerprint
			} else {
				w.lastEvidenceFingerprint = signal.Fingerprint
				strongFresh = true
				credentialFresh = signal.Kind == progressSignalKindCredential
			}
		}
	}
	// P4.22: only a target-facing observation may contribute target facts. A web
	// search page or a local file read is not a target observation even when it
	// echoes a hostname, a port or a hex token.
	accessFact := false
	flagFact := false
	if w.signalFactsAllowed(signal, result) {
		for _, fact := range targetFacts(result) {
			if w.seenFacts == nil {
				w.seenFacts = map[string]struct{}{}
			}
			if _, ok := w.seenFacts[fact]; !ok {
				w.seenFacts[fact] = struct{}{}
				strongFresh = true
				switch {
				case strings.HasPrefix(fact, "uid:"):
					accessFact = true
				case strings.HasPrefix(fact, "flag:"):
					flagFact = true
				}
			}
		}
	}
	if !strongFresh && !weakFresh {
		return false
	}

	// A weak-only fresh signal (an interactive session screen change) must not
	// reset the escalation budget the way strong proof does. It re-arms the
	// evidence window only a bounded number of times so an endless interactive
	// loop still escalates to a nudge, an advisory and a dead end.
	if !strongFresh {
		w.lastEvidenceFingerprint = weakFingerprint
		w.weakProgressTotal++
		if w.weakProgressRearms >= watchdogMaxWeakProgressRearms {
			return false
		}
		w.weakProgressRearms++
		w.evidenceSinceTrigger = true
		w.callsSinceEvidence = 0

		return true
	}

	if weakFresh {
		// A fresh weak fingerprint observed alongside strong proof still advances
		// the dedupe marker without counting as strong evidence.
		w.lastEvidenceFingerprint = weakFingerprint
	}

	// Access-without-flag tracking: access is a fresh shell identity fact, a
	// credential/session evidence class or an explicit credential evidence; proof
	// is a flag fact or a flag evidence class. First access starts the loop window.
	accessSeen := accessFact || isCredentialProgressClass(signal.Class)
	flagSeen := flagFact || strings.Contains(strings.ToLower(strings.TrimSpace(signal.Class)), "flag")
	if accessSeen && !w.accessObserved {
		w.accessObserved = true
		w.accessAt = time.Now()
		w.callsSinceAccess = 0
		w.accessFlagSeen = false
	}
	if flagSeen {
		w.accessFlagSeen = true
		w.callsSinceAccess = 0
	}

	if credentialFresh && !w.capabilityHintSent {
		w.capabilityHintPending = true
	}

	w.evidenceTotal++
	w.evidenceSinceTrigger = true
	w.callsSinceEvidence = 0
	w.markProgress()

	return true
}

// resultMentionsTarget reports whether a tool result names one of the declared
// targets. It lets a script run through a generic wrapper (python3 probe.py)
// contribute target facts when its output prints the target it probed.
func resultMentionsTarget(result string, targets []string) bool {
	if result == "" || len(targets) == 0 {
		return false
	}
	lower := strings.ToLower(result)
	for _, target := range targets {
		target = strings.ToLower(strings.TrimSpace(target))
		if target != "" && strings.Contains(lower, target) {
			return true
		}
	}

	return false
}

// signalFactsAllowed reports whether the result may contribute target facts to
// the progress window (P4.22). Structured evidence from a closing tool always
// may. An output or artifact may only when the call acted on a declared target
// (TargetFacing) or its result names a declared target; a web search or
// knowledge-store output never may, even when it echoes a target token: a
// documentation page or a stored guide is not a target observation.
func (w *progressWatchdog) signalFactsAllowed(signal subtaskProgressSignal, result string) bool {
	switch signal.Kind {
	case progressSignalKindEvidence, progressSignalKindCredential:
		return true
	}
	if signal.TargetFacing {
		return true
	}
	if signal.Tool == tools.WebSearchToolName || isMetaProgressTool(signal.Tool) {
		return false
	}

	return resultMentionsTarget(result, w.targets)
}

// sessionCapabilityHintMessage is the one-shot reminder injected when a session
// or credential evidence is observed (P4.22). It is generic: it applies to a
// web application, a service or a directory, and it points at the actions to
// enumerate rather than at a product or a box.
func sessionCapabilityHintMessage() string {
	return `<session_capability_hint>
An authenticated session or credential is now observed. Before more exploit research or cracking, run one bounded inventory of the actions this application, service or directory exposes: the identities it can manage (accounts, roles, password reset, impersonation, tokens), the storage mappings or shares of existing accounts (they reveal which paths the target reads, writes and serves), the upload, import and export features, and the settings that name a path or a command. Prefer the action whose effect lands where the objective is.
</session_capability_hint>`
}

// consumeCapabilityHint returns the one-shot session-capability reminder exactly
// once per subtask and marks it sent.
func (w *progressWatchdog) consumeCapabilityHint() string {
	if w == nil || !w.capabilityHintPending || w.capabilityHintSent {
		return ""
	}
	w.capabilityHintPending = false
	w.capabilityHintSent = true

	return sessionCapabilityHintMessage()
}

// evidenceEscalation drives the evidence cadence of a target subtask: a nudge at
// watchdogEvidenceNudgeCalls evidence-free calls, an adviser consultation at
// watchdogEvidenceAdvisoryCalls, and a dead end at watchdogEvidenceDeadEndCalls.
// The thresholds are cumulative: the counter is only cleared by new evidence, so
// a loop keeps climbing through the cadence while a productive subtask resets it.
func (w *progressWatchdog) evidenceNudgeThreshold() int {
	if w.evidenceNudgeCalls > 0 {
		return w.evidenceNudgeCalls
	}

	return watchdogEvidenceNudgeCalls
}

func (w *progressWatchdog) evidenceAdvisoryThreshold() int {
	if w.evidenceAdvisoryCalls > 0 {
		return w.evidenceAdvisoryCalls
	}

	return watchdogEvidenceAdvisoryCalls
}

func (w *progressWatchdog) evidenceDeadEndThreshold() int {
	if w.evidenceDeadEndCalls > 0 {
		return w.evidenceDeadEndCalls
	}

	return watchdogEvidenceDeadEndCalls
}

func (w *progressWatchdog) evidenceEscalation() watchdogAction {
	if w.callsSinceEvidence < w.evidenceNudgeThreshold() {
		return watchdogContinue
	}

	action := watchdogContinue
	switch {
	case w.callsSinceEvidence >= w.evidenceDeadEndThreshold() && w.nudges > 0 && (!w.adviserEnabled || w.advisories > 0):
		action = watchdogDeadEnd
	case w.callsSinceEvidence >= w.evidenceAdvisoryThreshold() && w.adviserEnabled && w.advisories == 0:
		w.advisories++
		action = watchdogAdvisory
	case w.nudges == 0:
		w.nudges++
		action = watchdogNudge
	}
	if action == watchdogContinue {
		return action
	}

	w.lastTriggerReason = "no_evidence"
	w.lastTriggerCalls = w.callsSinceEvidence
	w.triggerHadEvidence = w.evidenceSinceTrigger
	w.evidenceSinceTrigger = false

	return action
}

// accessEscalation raises one recap advisory when an access was observed but no
// objective proof followed within the call or time budget. It shares the advisory
// budget with the evidence cadence, never forces a dead end by itself, and fires
// at most once per subtask.
func (w *progressWatchdog) accessEscalation(now time.Time) watchdogAction {
	if !w.accessObserved || w.accessFlagSeen || w.accessLoopAdvisorySent {
		return watchdogContinue
	}
	callsReached := w.callsSinceAccess >= watchdogAccessLoopCalls
	timeReached := !w.accessAt.IsZero() && now.Sub(w.accessAt) >= watchdogAccessLoopDuration
	if !callsReached && !timeReached {
		return watchdogContinue
	}
	if !w.adviserEnabled || w.advisories >= watchdogMaxAdvisories {
		return watchdogContinue
	}
	w.advisories++
	w.accessLoopAdvisorySent = true
	w.lastTriggerReason = "access_without_flag"
	w.lastTriggerCalls = w.callsSinceAccess

	return watchdogAdvisory
}

// observeResult records a tool result fingerprint. For a subtask that does not
// interact with a declared target, a genuinely new output is progress and
// re-arms the stall window. Repeated identical output never counts. Once the
// polling streak is over the threshold the output is not trusted as progress
// any more: a polled job that keeps changing its output would otherwise re-arm
// the stall window forever.
func (w *progressWatchdog) observeResult(_ string, result string) {
	if w == nil || !w.enabled || w.expectsTarget() {
		return
	}
	if w.pollingStreak > watchdogMaxPollingStreak {
		return
	}

	fingerprint := outputFingerprint(result)
	if fingerprint == "" || fingerprint == w.lastOutputFingerprint {
		return
	}
	w.lastOutputFingerprint = fingerprint
	w.markProgress()
}

// markProgress resets the escalation counters after a genuinely new progress
// signal: the agent moved forward, so the nudge/advisory budget starts over.
// extensions is preserved, it bounds how many times the adviser may extend.
func (w *progressWatchdog) markProgress() {
	w.callsSinceContact = 0
	w.stallWindows = 0
	w.pathRepeats = 0
	w.sameToolCount = 0
	w.pollingStreak = 0
	w.crackingPollCount = 0
	w.crackingPollStage = 0
	w.nudges = 0
	w.advisories = 0
	w.deadEndPending = false
	w.credentialAttackCount = 0
}

// grantExtension grants a bounded extension after a watchdog adviser verdict of
// PLAN or EXEC. It is granted only when the adviser formulates a concrete new
// hypothesis (a PLAN verdict) or when real evidence was observed since the last
// escalation (P4.2), is bounded to watchdogMaxExtensions per subtask, and only
// opens a fresh evidence window. It resets the nudge/advisory budget only when
// proof backs the extension: without proof the escalation stays consumed so the
// next evidence-free window still reaches the dead end.
func (w *progressWatchdog) grantExtension(newHypothesis bool) bool {
	if w == nil || w.extensions >= watchdogMaxExtensions {
		return false
	}
	if !w.triggerHadEvidence && !newHypothesis {
		return false
	}
	w.extensions++
	w.callsSinceEvidence = 0
	// A granted extension is a fresh bounded attempt, so restart the access loop
	// call counter too. The one-shot recap flag is kept: the advisory fires once.
	w.callsSinceAccess = 0
	w.crackingPollCount = 0
	w.crackingPollStage = 0
	if w.triggerHadEvidence {
		w.nudges = 0
		w.advisories = 0
	}
	w.triggerHadEvidence = false
	w.evidenceSinceTrigger = false

	return true
}

// markDeadEndPending signals the performer loop that the watchdog declared a
// dead end and the chain must close gracefully. It also seals the dead end on
// the subtask (P4.17) so the orchestrator cannot keep delegating on the same
// subtask after a child chain was closed for lack of progress.
func (w *progressWatchdog) markDeadEndPending() {
	if w == nil {
		return
	}
	w.deadEndPending = true
	w.deadEndSealed = true
}

// isDelegationToolName reports whether a tool call delegates work to another
// agent chain. After a dead end is sealed on a subtask, further delegation is
// refused; advice, done and hack_result stay available so the orchestrator can
// close the subtask cleanly.
func isDelegationToolName(name string) bool {
	switch name {
	case tools.PentesterToolName, tools.CoderToolName, tools.MaintenanceToolName, tools.MemoristToolName, tools.SearchToolName:
		return true
	default:
		return false
	}
}

// consumeDeadEndPending reports whether a dead end was requested and clears it.
func (w *progressWatchdog) consumeDeadEndPending() bool {
	if w == nil || !w.deadEndPending {
		return false
	}
	w.deadEndPending = false

	return true
}

func (w *progressWatchdog) nextAction() watchdogAction {
	w.lastTriggerCalls = w.callsSinceContact
	w.lastTriggerPath = w.lastPath
	w.lastTriggerRepeats = w.pathRepeats
	w.callsSinceContact = 0
	w.stallWindows = 0
	w.pathRepeats = 0
	w.credentialAttackCount = 0
	w.triggerHadEvidence = w.evidenceSinceTrigger
	w.evidenceSinceTrigger = false

	if w.adviserEnabled && w.advisories < w.nudges && w.advisories < watchdogMaxAdvisories {
		w.advisories++

		return watchdogAdvisory
	}
	if w.nudges < watchdogMaxNudges {
		w.nudges++

		return watchdogNudge
	}
	if w.adviserEnabled && w.advisories < watchdogMaxAdvisories {
		w.advisories++

		return watchdogAdvisory
	}

	// Nudges and advisories are exhausted without progress: escalate to a dead
	// end instead of continuing silently.
	return watchdogDeadEnd
}

// crackingPollEscalation escalates a repeated polling of a cracking job in
// bounded steps: a nudge on the fourth cumulative poll, an adviser advisory on
// the eighth, and a graceful dead end on the twelfth, until a new cracking
// launch, a genuine progress signal or an extension resets the counter.
func (w *progressWatchdog) crackingPollEscalation() (watchdogAction, bool) {
	if w == nil {
		return watchdogContinue, false
	}
	switch {
	case w.crackingPollStage == 0 && w.crackingPollCount >= watchdogCrackingPollNudge:
		w.crackingPollStage = 1
	case w.crackingPollStage == 1 && w.crackingPollCount >= watchdogCrackingPollAdvisory:
		w.crackingPollStage = 2
	case w.crackingPollStage == 2 && w.crackingPollCount >= watchdogCrackingPollDeadEnd:
		w.crackingPollStage = 3
	default:
		return watchdogContinue, false
	}
	w.lastTriggerReason = "cracking_polling"
	if w.crackingPollStage == 3 {
		w.nudges = watchdogMaxNudges
		w.advisories = watchdogMaxAdvisories
	}

	return w.nextAction(), true
}

// deadEndMessage tells the agent that the watchdog gave up on this approach and
// asks for a graceful, evidence-preserving closure of the subtask.
func (w *progressWatchdog) deadEndMessage() string {
	elapsed := "unknown"
	if !w.anchor.IsZero() {
		elapsed = time.Since(w.anchor).Round(time.Second).String()
	}

	return fmt.Sprintf(`<progress_watchdog>
No progress after the nudge and advisory budget (subtask type: %s, title: %q, calls total: %d, calls since last evidence: %d, nudges: %d, advisories: %d, extensions: %d, elapsed: %s).
Recent activity: %s.
Stop now, preserve the evidence, and close this subtask as blocked, stating in one sentence why it is a dead end, or name a genuinely new hypothesis if one exists. Do not re-delegate the same approach.
</progress_watchdog>`, w.typeOrUnspecified(), w.title, w.callsTotal, w.callsSinceEvidence, w.nudges, w.advisories, w.extensions, elapsed, w.recentSummary())
}

func (w *progressWatchdog) nudgeMessage(now time.Time) string {
	elapsed := "unknown"
	if !w.anchor.IsZero() {
		elapsed = now.Sub(w.anchor).Round(time.Second).String()
	}
	budget := "none"
	if w.budgetSeconds > 0 {
		budget = fmt.Sprintf("%ds", w.budgetSeconds)
	}

	// P4.1: the evidence-cadence nudge asks the agent to state its hypothesis and
	// run the single deciding test, or close as a dead end, instead of repeating
	// the same checks. It applies whether or not the subtask is touching a target.
	if w.lastTriggerReason == "no_evidence" {
		return fmt.Sprintf(`<progress_watchdog>
No new evidence in the last %d tool calls (subtask type: %s, title: %q, calls total: %d, elapsed %s, planned budget %s).
Recent activity: %s.
No new uid, host/port, service, secret, flag or structured evidence was observed. State the current hypothesis and the observable that would confirm or refute it, then run the single test that decides it. If no such test remains, close this subtask as a dead end. Do not repeat the same checks or re-read the same local sources.
</progress_watchdog>`, w.lastTriggerCalls, w.typeOrUnspecified(), w.title, w.callsTotal, elapsed, budget, w.recentSummary())
	}

	targets := w.targets
	if len(targets) > 3 {
		targets = targets[:3]
	}
	reason := ""
	pivotGuidance := ""
	switch w.lastTriggerReason {
	case "budget":
		reason = fmt.Sprintf(" (planned budget %s exceeded)", budget)
	case "local_repeat":
		reason = fmt.Sprintf(" (same local artifact read %d times)", w.lastTriggerRepeats)
	case "same_tool":
		reason = fmt.Sprintf(" (same tool %s repeated %d times)", w.lastToolName, w.sameToolCount)
	case "credential_attack":
		reason = " (credential attacks repeated without a result; pivot to discovery)"
		pivotGuidance = "\nBrute-forcing and password attacks are rarely the entry point. Stop spending this subtask on blind credential attacks: pivot to discovery (enumerate accounts and services, exposed files/git/config, default or anonymous services, vhosts/subdomains, version to CVE, application logic). Send offline cracking to a background job instead of blocking on it."
	case "cracking_polling":
		reason = fmt.Sprintf(" (cracking job polled %d times without a new result; stop polling)", w.crackingPollCount)
		pivotGuidance = "\nStop polling the cracking job (hashcat/john --show, potfile, process check, log tail). A detached cracking job runs to its bounded cap on its own and the harness injects its result when it finishes. Do not call the cracker or read its potfile/log again in this subtask: work on another hypothesis or close this path."
	}

	if !w.expectsTarget() {
		return fmt.Sprintf(`<progress_watchdog>
No measurable progress in the last %d tool calls%s (subtask type: %s, elapsed %s, planned budget %s).
Recent activity: %s.%s
This subtask is not interacting with a target. Make a concrete change that produces a new artifact or new output, then decide.
If the objective is impossible or self-contradictory as written, close this subtask as blocked and state the contradiction in one sentence.
</progress_watchdog>`, w.lastTriggerCalls, reason, w.typeOrUnspecified(), elapsed, budget, w.recentSummary(), pivotGuidance)
	}

	return fmt.Sprintf(`<progress_watchdog>
No interaction with the declared target(s) in the last %d tool calls%s (subtask type: %s, elapsed %s, planned budget %s).
Declared target(s): %s.
Recent activity: %s.%s
This subtask cannot be validated locally. Run the smallest target probe now (send the first payload or request and read the response), then decide. Do not build more local tooling before that probe.
If the objective is impossible or self-contradictory as written, close this subtask as blocked and state the contradiction in one sentence.
</progress_watchdog>`, w.lastTriggerCalls, reason, w.typeOrUnspecified(), elapsed, budget, strings.Join(targets, ", "), w.recentSummary(), pivotGuidance)
}

func (w *progressWatchdog) advisoryFacts(now time.Time) string {
	elapsed := "unknown"
	if !w.anchor.IsZero() {
		elapsed = now.Sub(w.anchor).Round(time.Second).String()
	}
	budget := "none"
	if w.budgetSeconds > 0 {
		budget = fmt.Sprintf("%ds", w.budgetSeconds)
	}

	if w.lastTriggerReason == "no_evidence" {
		return fmt.Sprintf("An agent has spent %d tool calls in subtask %q (type %s) without new evidence or a new target fact (no new uid, host/port, service, secret, flag or structured evidence). Elapsed %s, planned budget %s. Recent activity: %s. Assess whether a concrete new hypothesis remains; if the current approach is a rabbit hole with no new hypothesis, answer ABORT.", w.lastTriggerCalls, w.title, w.typeOrUnspecified(), elapsed, budget, w.recentSummary())
	}

	if w.lastTriggerReason == "access_without_flag" {
		return fmt.Sprintf("An agent obtained access in subtask %q (type %s), but no objective proof (flag or confirmed objective) followed in %d tool calls. Elapsed %s, planned budget %s. Recent activity: %s. The access is not the objective: ask the agent to state the objective location or required identity and one concrete next hypothesis, or answer ABORT if none remains.", w.title, w.typeOrUnspecified(), w.lastTriggerCalls, elapsed, budget, w.recentSummary())
	}

	if !w.expectsTarget() {
		return fmt.Sprintf("An agent has spent %d tool calls in subtask %q (type %s) without measurable progress (new artifact or new output). Elapsed %s, planned budget %s. Trigger: %s. Recent activity: %s.", w.lastTriggerCalls, w.title, w.typeOrUnspecified(), elapsed, budget, w.lastTriggerReason, w.recentSummary())
	}

	return fmt.Sprintf("An agent has spent %d tool calls in subtask %q (type %s) without any interaction with the declared target(s) %s. Elapsed %s, planned budget %s. Trigger: %s. Recent activity: %s.", w.lastTriggerCalls, w.title, w.typeOrUnspecified(), strings.Join(w.targets, ", "), elapsed, budget, w.lastTriggerReason, w.recentSummary())
}

func (w *progressWatchdog) recentSummary() string {
	type entry struct {
		name  string
		count int
	}
	entries := make([]entry, 0, len(w.toolCounts))
	for name, count := range w.toolCounts {
		entries = append(entries, entry{name: name, count: count})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].count != entries[j].count {
			return entries[i].count > entries[j].count
		}

		return entries[i].name < entries[j].name
	})
	parts := make([]string, 0, 4)
	for i, e := range entries {
		if i >= 3 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s x%d", e.name, e.count))
	}
	if w.lastTriggerPath != "" {
		parts = append(parts, fmt.Sprintf("local path %s x%d", w.lastTriggerPath, w.lastTriggerRepeats))
	}
	if len(parts) == 0 {
		return "none"
	}

	return strings.Join(parts, ", ")
}

func (w *progressWatchdog) typeOrUnspecified() string {
	if strings.TrimSpace(w.subtaskType) == "" {
		return "unspecified"
	}

	return w.subtaskType
}

func formatWatchdogResponse(original, nudge string) string {
	if nudge == "" {
		return original
	}

	return original + "\n\n" + nudge
}

// agentTargetCapable reports whether an agent type has terminal or browser
// access and can therefore meaningfully contact a declared target. Limited
// agents (searcher, generator, refiner, adviser, enricher, reporter, reflector,
// simple and friends) never probe a target: watching them for target contact
// only produces false nudges inside their 20-call chain cap.
func agentTargetCapable(agentType pconfig.ProviderOptionsType) bool {
	switch agentType {
	case pconfig.OptionsTypePrimaryAgent, pconfig.OptionsTypePentester,
		pconfig.OptionsTypeCoder, pconfig.OptionsTypeInstaller:
		return true
	default:
		return false
	}
}

// watchdogTargets extracts the declared targets from the subtask texts, the
// parent task input and the flow input.
func (fp *flowProvider) watchdogTargets(ctx context.Context, taskID *int64, subtask database.Subtask) []string {
	texts := []string{subtask.Title, subtask.Description}
	if taskID != nil {
		if task, err := fp.db.GetTask(ctx, *taskID); err == nil {
			texts = append(texts, task.Input)
		}
	}
	texts = append(texts, fp.flowInput)

	return extractTargets(texts...)
}

// newProgressWatchdog keeps the historical signature for callers and tests: it
// builds a target-capable observer (pentester semantics). Performer chains call
// newProgressWatchdogForAgent with their actual agent type.
func (fp *flowProvider) newProgressWatchdog(ctx context.Context, taskID, subtaskID *int64) *progressWatchdog {
	return fp.newProgressWatchdogForAgent(ctx, pconfig.OptionsTypePentester, taskID, subtaskID)
}

// newProgressWatchdogForAgent loads the subtask and task texts, extracts the
// declared targets and returns the persistent observer of the subtask. Every
// failure is fail-open: the chain runs exactly as before. Setup, coding and
// reporting subtasks (or plans with no target) are also observed, using
// artifact/output progress instead of target contact.
//
// The observer state is owned by the unified SubtaskLedger carried by ctx, not
// by a provider map. The target-contact watchdog is disabled for agents that
// cannot contact a target (limited chains such as searcher, generator or
// refiner) when the subtask expects one. Non-target subtasks keep the
// artifact/output observer for every agent.
func (fp *flowProvider) newProgressWatchdogForAgent(
	ctx context.Context,
	agentType pconfig.ProviderOptionsType,
	taskID, subtaskID *int64,
) *progressWatchdog {
	if !fp.progressWatchdogEnabled || subtaskID == nil || fp.db == nil {
		return nil
	}

	ledger := SubtaskLedgerFromContext(ctx)
	if ledger != nil {
		if existing := ledger.Observer(); existing != nil {
			if !agentTargetCapable(agentType) && existing.expectsTarget() {
				return nil
			}

			return existing
		}
	}

	subtask, err := fp.db.GetSubtask(ctx, *subtaskID)
	if err != nil {
		logrus.WithContext(ctx).WithError(err).Debug("progress watchdog disabled: subtask unavailable")

		return nil
	}

	subtaskType := ""
	if subtask.Type.Valid {
		subtaskType = subtask.Type.String
	}
	targets := fp.watchdogTargets(ctx, taskID, subtask)
	if !agentTargetCapable(agentType) && subtaskExpectsTarget(subtaskType, targets) {
		logrus.WithContext(ctx).WithFields(logrus.Fields{
			"subtask_id":   *subtaskID,
			"subtask_type": subtaskType,
			"agent_type":   agentType,
		}).Debug("progress watchdog skipped for a non-target-capable agent on a target subtask")

		return nil
	}

	budgetSeconds := 0
	if subtask.BudgetSeconds.Valid {
		budgetSeconds = int(subtask.BudgetSeconds.Int32)
	}
	// The budget window starts at the first observation, not at
	// subtask.CreatedAt: a queued subtask (created long before its first
	// chain) must not fire the budget trigger on its very first call.
	anchor := time.Now()
	repeatLimit := fp.progressLocalRepeatLimit
	if repeatLimit <= 0 {
		repeatLimit = 12
	}
	budgetFactor := fp.progressBudgetFactor
	if budgetFactor <= 0 {
		budgetFactor = 3
	}
	sameToolLimit := 0
	if fp.cfg != nil && fp.cfg.ExecutionMonitorEnabled && fp.cfg.ExecutionMonitorSameToolLimit > 0 {
		sameToolLimit = fp.cfg.ExecutionMonitorSameToolLimit
	}

	watchdog := &progressWatchdog{
		enabled:               true,
		adviserEnabled:        fp.progressAdviserEnabled,
		title:                 subtask.Title,
		subtaskType:           subtaskType,
		targets:               targets,
		stallCalls:            stallThreshold(subtaskType, fp.progressStallCalls),
		repeatLimit:           repeatLimit,
		budgetFactor:          budgetFactor,
		budgetSeconds:         budgetSeconds,
		anchor:                anchor,
		sameToolLimit:         sameToolLimit,
		requiredStallWindows:  fp.progressStallWindows,
		credentialAttackLimit: fp.progressCredentialAttackLimit,
		evidenceNudgeCalls:    fp.progressEvidenceNudgeCalls,
		evidenceAdvisoryCalls: fp.progressEvidenceAdvisoryCalls,
		evidenceDeadEndCalls:  fp.progressEvidenceDeadEndCalls,
		toolCounts:            map[string]int{},
	}

	if ledger != nil {
		ledger.SetObserver(watchdog)
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"subtask_id":   *subtaskID,
		"subtask_type": subtaskType,
		"targets":      targets,
		"stall_calls":  watchdog.stallCalls,
	}).Debug("progress watchdog enabled")

	return watchdog
}

// getRecentMessages returns the last section messages from the chain
func getRecentMessages(chain []llms.MessageContent) []map[string]string {
	var messages []map[string]string

	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return messages
	}

	lastSection := ast.Sections[len(ast.Sections)-1]
	if len(lastSection.Body) == 0 {
		return messages
	}

	for idx := len(lastSection.Body) - 1; idx >= 0 && len(messages) < extractLastMessagesCount; idx-- {
		pair := lastSection.Body[idx]
		if pair.Type != cast.RequestResponse {
			continue
		}

		for _, tc := range pair.GetToolCallsInfo().CompletedToolCalls {
			message := getToolCallMessage(tc.ToolCall.FunctionCall)
			if message != nil {
				messages = append(messages, message)
			}
		}
	}

	slices.Reverse(messages)

	return messages
}

func cutString(s string, maxLength int) string {
	if len(s) <= maxLength {
		return s
	}

	return s[:maxLength] + "...[truncated full size is " + strconv.Itoa(len(s)) + " bytes]"
}

func formatToolCallArguments(args string) string {
	var v map[string]any
	if err := json.Unmarshal(json.RawMessage(args), &v); err != nil {
		return ""
	}

	delete(v, "message")
	var keys []string
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buffer strings.Builder
	for _, k := range keys {
		value, err := json.Marshal(v[k])
		if err != nil {
			continue
		}
		fmt.Fprintf(&buffer, "<field name=\"%s\">%s</field>\n", k, cutString(string(value), 256))
	}

	return buffer.String()
}

func getToolCallInfo(toolCall *cast.ToolCallPair) map[string]string {
	if toolCall == nil {
		return nil
	}

	if toolCall.ToolCall.FunctionCall == nil {
		return nil
	}

	return map[string]string{
		"name":   toolCall.ToolCall.FunctionCall.Name,
		"args":   formatToolCallArguments(toolCall.ToolCall.FunctionCall.Arguments),
		"result": cutString(toolCall.Response.Content, 1024),
	}
}

// extractToolCallsFromChain extracts all tool calls from the message chain
func extractToolCallsFromChain(chain []llms.MessageContent) []map[string]string {
	return extractToolCallsFromChainLimit(chain, extractToolCallsCount)
}

func extractToolCallsFromChainLimit(chain []llms.MessageContent, limit int) []map[string]string {
	var toolCalls []map[string]string

	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return toolCalls
	}

	lastSection := ast.Sections[len(ast.Sections)-1]
	if len(lastSection.Body) == 0 {
		return toolCalls
	}

	for idx := len(lastSection.Body) - 1; idx >= 0 && len(toolCalls) < limit; idx-- {
		pair := lastSection.Body[idx]
		if pair.Type != cast.RequestResponse {
			continue
		}

		toolCallsInfo := pair.GetToolCallsInfo()
		for _, tc := range toolCallsInfo.CompletedToolCalls {
			info := getToolCallInfo(tc)
			if info != nil {
				toolCalls = append(toolCalls, info)
			}
		}
	}

	slices.Reverse(toolCalls)

	return toolCalls
}

// extractAgentPromptFromChain extracts the agent prompt from the message chain
func extractAgentPromptFromChain(chain []llms.MessageContent) string {
	ast, err := cast.NewChainAST(chain, true)
	if err != nil {
		return ""
	}

	lastSection := ast.Sections[len(ast.Sections)-1]
	if len(lastSection.Body) == 0 {
		return ""
	}

	if lastSection.Header == nil {
		return ""
	}

	humanMessage := lastSection.Header.HumanMessage
	if humanMessage == nil {
		return ""
	}

	var parts []string
	for _, part := range humanMessage.Parts {
		if text, ok := part.(llms.TextContent); ok && text.Text != "" {
			parts = append(parts, text.Text)
		}
	}

	return strings.Join(parts, "\n")
}

// formatEnhancedToolResponse formats tool response with optional mentor analysis
func formatEnhancedToolResponse(originalResult, mentorAnalysis string) string {
	if mentorAnalysis == "" {
		return originalResult
	}

	return fmt.Sprintf(`<enhanced_response>
<original_result>
%s
</original_result>

<mentor_analysis>
%s
</mentor_analysis>
</enhanced_response>`, originalResult, mentorAnalysis)
}

func extractHistoryFromHumanMessage(msg *llms.MessageContent) string {
	if msg == nil {
		return ""
	}

	if msg.Role != llms.ChatMessageTypeHuman {
		return ""
	}

	var parts []string
	for _, part := range msg.Parts {
		if text, ok := part.(llms.TextContent); ok && text.Text != "" {
			parts = append(parts, text.Text)
		}
	}

	msgText := strings.Join(parts, "\n")
	msgParts := strings.Split(msgText, toolCallsHistorySeparator)
	if len(msgParts) < 2 {
		return ""
	}

	return strings.Trim(msgParts[len(msgParts)-1], "\n\t\r ")
}

func appendNewToolCallsToHistory(history string, toolCalls []map[string]string) string {
	var buffer strings.Builder

	buffer.WriteString(history)
	if history != "" {
		buffer.WriteString("\n")
	}

	for _, toolCall := range toolCalls {
		fmt.Fprintf(&buffer, "<tool_call>\n<name>%s</name>\n<arguments>\n%s\n</arguments>\n<result>%s</result>\n</tool_call>\n",
			toolCall["name"], toolCall["args"], toolCall["result"])
	}

	return buffer.String()
}

func combineHistoryToolCallsToHumanMessage(history, msg string) string {
	return fmt.Sprintf("%s\n\n%s\n\n%s", msg, toolCallsHistorySeparator, history)
}

func enrichLogrusFields(flowID int64, taskID, subtaskID *int64, fields logrus.Fields) logrus.Fields {
	if fields == nil {
		fields = logrus.Fields{}
	}

	fields["flow_id"] = flowID
	if taskID != nil {
		fields["task_id"] = *taskID
	}
	if subtaskID != nil {
		fields["subtask_id"] = *subtaskID
	}

	return fields
}
