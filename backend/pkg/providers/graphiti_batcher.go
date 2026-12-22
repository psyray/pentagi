package providers

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"pentagi/pkg/graphiti"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/observability/langfuse"
	"pentagi/pkg/providers/pconfig"

	"github.com/sirupsen/logrus"
)

const (
	defaultGraphitiBatchMaxItems      = 10
	defaultGraphitiBatchMaxChars      = 7200 // Graphiti truncates an episode to 8000 chars (text_utils.py)
	defaultGraphitiBatchResultChars   = 800
	defaultGraphitiBatchMaxAgeSeconds = 20
	defaultGraphitiBatchTools         = "terminal,file"

	// Room reserved for the batch header and separators when deciding whether the
	// next item still fits under the episode content budget.
	graphitiBatchHeaderReserve = 256
	// A tool description is long and identical across the batch: keep a short cue,
	// the evidence lives in the arguments and the result.
	graphitiBatchDescriptionChars = 160
)

type graphitiBatchKey struct {
	groupID   string
	taskID    int64
	subtaskID int64
	agentType pconfig.ProviderOptionsType
	toolName  string
}

type graphitiBatchItem struct {
	content string
	at      time.Time
}

type graphitiBatch struct {
	key     graphitiBatchKey
	items   []graphitiBatchItem
	chars   int
	firstAt time.Time
	timer   *time.Timer
}

// graphitiBatcher accumulates consecutive target tool executions of a subtask
// into one episode. Graphiti extracts one LLM episode per message, so batching
// is the lever that keeps ingestion within the flow instead of falling hours
// behind it.
type graphitiBatcher struct {
	mx      sync.Mutex
	batches map[graphitiBatchKey]*graphitiBatch
	fp      *flowProvider
}

func (fp *flowProvider) graphitiBatcher() *graphitiBatcher {
	fp.graphitiBatchOnce.Do(func() {
		fp.graphitiBatches = &graphitiBatcher{
			batches: make(map[graphitiBatchKey]*graphitiBatch),
			fp:      fp,
		}
	})

	return fp.graphitiBatches
}

// graphitiBatchSettings reads the batch limits, falling back to defaults so a
// partially configured provider never disables batching by accident.
func (fp *flowProvider) graphitiBatchSettings() (
	enabled bool,
	tools map[string]bool,
	maxItems, maxChars, resultChars int,
	maxAge time.Duration,
) {
	if fp.cfg == nil || !fp.cfg.GraphitiBatchEnabled {
		return false, nil, 0, 0, 0, 0
	}

	maxItems = fp.cfg.GraphitiBatchMaxItems
	if maxItems <= 0 {
		maxItems = defaultGraphitiBatchMaxItems
	}
	maxChars = fp.cfg.GraphitiBatchMaxChars
	if maxChars <= 0 {
		maxChars = defaultGraphitiBatchMaxChars
	}
	resultChars = fp.cfg.GraphitiBatchResultChars
	if resultChars <= 0 {
		resultChars = defaultGraphitiBatchResultChars
	}
	age := fp.cfg.GraphitiBatchMaxAgeSeconds
	if age <= 0 {
		age = defaultGraphitiBatchMaxAgeSeconds
	}

	rawTools := fp.cfg.GraphitiBatchTools
	if strings.TrimSpace(rawTools) == "" {
		rawTools = defaultGraphitiBatchTools
	}
	tools = make(map[string]bool)
	for _, name := range strings.Split(rawTools, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "" {
			tools[name] = true
		}
	}

	return true, tools, maxItems, maxChars, resultChars, time.Duration(age) * time.Second
}

// graphitiBatchDecision reports whether a tool execution belongs to a batch
// and the per-item result budget that keeps a batch inside one episode.
func (fp *flowProvider) graphitiBatchDecision(toolName string) (bool, int) {
	enabled, tools, _, _, resultChars, _ := fp.graphitiBatchSettings()
	if !enabled {
		return false, 0
	}

	return tools[strings.ToLower(toolName)], resultChars
}

func (fp *flowProvider) enqueueGraphitiToolBatch(
	groupID string,
	agentType pconfig.ProviderOptionsType,
	toolName, block string,
	taskID, subtaskID *int64,
	at time.Time,
) {
	_, _, maxItems, maxChars, _, maxAge := fp.graphitiBatchSettings()
	if maxItems <= 0 {
		maxItems = defaultGraphitiBatchMaxItems
	}
	if maxChars <= 0 {
		maxChars = defaultGraphitiBatchMaxChars
	}
	if maxAge <= 0 {
		maxAge = defaultGraphitiBatchMaxAgeSeconds * time.Second
	}

	key := graphitiBatchKey{
		groupID:   groupID,
		taskID:    -1,
		subtaskID: -1,
		agentType: agentType,
		toolName:  strings.ToLower(toolName),
	}
	if taskID != nil {
		key.taskID = *taskID
	}
	if subtaskID != nil {
		key.subtaskID = *subtaskID
	}

	fp.graphitiBatcher().add(key, block, at, maxItems, maxChars, maxAge)
}

func (fp *flowProvider) flushGraphitiToolBatches(groupID string) {
	fp.graphitiBatcher().flushGroup(groupID)
}

func (b *graphitiBatcher) add(
	key graphitiBatchKey,
	block string,
	at time.Time,
	maxItems, maxChars int,
	maxAge time.Duration,
) {
	if at.IsZero() {
		at = time.Now()
	}

	var flush []*graphitiBatch

	b.mx.Lock()

	batch := b.batches[key]
	if batch != nil && (len(batch.items)+1 > maxItems ||
		batch.chars+len(block)+len("\n---\n")+graphitiBatchHeaderReserve > maxChars) {
		flush = append(flush, b.detachLocked(key, batch))
		batch = nil
	}

	if batch == nil {
		batch = &graphitiBatch{key: key, firstAt: at}
		b.batches[key] = batch
	}

	// The age limit is an inactivity window: an agent that keeps working fills the
	// batch, a pause of maxAge flushes what the burst produced.
	if batch.timer != nil {
		batch.timer.Stop()
	}
	batch.timer = time.AfterFunc(maxAge, func() { b.flushKey(key) })

	batch.items = append(batch.items, graphitiBatchItem{content: block, at: at})
	batch.chars += len(block) + len("\n---\n")

	if len(batch.items) >= maxItems || batch.chars+graphitiBatchHeaderReserve >= maxChars {
		flush = append(flush, b.detachLocked(key, batch))
	}

	b.mx.Unlock()

	for _, item := range flush {
		if item != nil {
			b.fp.flushGraphitiBatch(item)
		}
	}
}

func (b *graphitiBatcher) detachLocked(key graphitiBatchKey, batch *graphitiBatch) *graphitiBatch {
	if batch == nil {
		return nil
	}
	delete(b.batches, key)
	if batch.timer != nil {
		batch.timer.Stop()
		batch.timer = nil
	}

	return batch
}

func (b *graphitiBatcher) flushKey(key graphitiBatchKey) {
	b.mx.Lock()
	batch := b.batches[key]
	if batch == nil {
		b.mx.Unlock()
		return
	}
	batch = b.detachLocked(key, batch)
	b.mx.Unlock()

	b.fp.flushGraphitiBatch(batch)
}

func (b *graphitiBatcher) flushGroup(groupID string) {
	var batches []*graphitiBatch

	b.mx.Lock()
	for key, batch := range b.batches {
		if key.groupID == groupID {
			if detached := b.detachLocked(key, batch); detached != nil {
				batches = append(batches, detached)
			}
		}
	}
	b.mx.Unlock()

	sort.SliceStable(batches, func(i, j int) bool {
		return batches[i].firstAt.Before(batches[j].firstAt)
	})

	for _, batch := range batches {
		b.fp.flushGraphitiBatch(batch)
	}
}

func (fp *flowProvider) flushGraphitiBatch(batch *graphitiBatch) {
	if batch == nil || len(batch.items) == 0 {
		return
	}
	if fp.graphitiClient == nil || !fp.graphitiClient.IsEnabled() {
		return
	}

	_, _, _, maxChars, _, _ := fp.graphitiBatchSettings()
	if maxChars <= 0 {
		maxChars = defaultGraphitiBatchMaxChars
	}

	content := composeGraphitiBatchContent(batch, fp.flowID, maxChars)
	if content == "" {
		return
	}

	timestamp := batch.firstAt
	if timestamp.IsZero() {
		timestamp = time.Now()
	}

	message := graphiti.Message{
		Content:           content,
		Author:            fmt.Sprintf("%s Agent", string(batch.key.agentType)),
		Timestamp:         timestamp,
		Name:              fmt.Sprintf("tool_execution_%s", batch.key.toolName),
		SourceDescription: graphitiBatchSourceDescription(fp.flowID, batch.key),
	}

	writeTimeout := 30 * time.Second
	if timeout := fp.graphitiClient.GetTimeout(); timeout > 0 {
		writeTimeout = timeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()

	ctx, observation := obs.Observer.NewObservation(ctx)
	storeEvaluator := observation.Evaluator(
		langfuse.WithEvaluatorName("store tool execution batch to graphiti"),
		langfuse.WithEvaluatorInput([]graphiti.Message{message}),
		langfuse.WithEvaluatorMetadata(langfuse.Metadata{
			"group_id":    batch.key.groupID,
			"agent_type":  batch.key.agentType,
			"tool_name":   batch.key.toolName,
			"batch_items": len(batch.items),
			"batch_chars": len(content),
			"task_id":     graphitiBatchScopeID(batch.key.taskID),
			"subtask_id":  graphitiBatchScopeID(batch.key.subtaskID),
		}),
	)

	ctx, observation = storeEvaluator.Observation(ctx)
	if err := fp.storeToGraphiti(ctx, observation, batch.key.groupID, []graphiti.Message{message}); err != nil {
		storeEvaluator.End(
			langfuse.WithEvaluatorStatus(err.Error()),
			langfuse.WithEvaluatorLevel(langfuse.ObservationLevelError),
		)
		logrus.WithError(err).
			WithField("group_id", batch.key.groupID).
			WithField("batch_items", len(batch.items)).
			Warn("failed to store tool execution batch to graphiti")
		return
	}

	storeEvaluator.End(langfuse.WithEvaluatorStatus("success"))
}

func composeGraphitiBatchContent(batch *graphitiBatch, flowID int64, maxChars int) string {
	if batch == nil || len(batch.items) == 0 {
		return ""
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Batch of %d %s tool executions in flow %d",
		len(batch.items), batch.key.toolName, flowID)
	if batch.key.taskID >= 0 {
		fmt.Fprintf(&sb, ", task %d", batch.key.taskID)
	}
	if batch.key.subtaskID >= 0 {
		fmt.Fprintf(&sb, ", subtask %d", batch.key.subtaskID)
	}
	for i, item := range batch.items {
		if i == 0 {
			sb.WriteString("\n\n")
		} else {
			sb.WriteString("\n---\n")
		}
		sb.WriteString(item.content)
	}

	content := sb.String()
	if maxChars > 0 && len(content) > maxChars {
		content = truncateUTF8(content, maxChars) + "\n... [batch truncated]"
	}

	return content
}

func graphitiBatchSourceDescription(flowID int64, key graphitiBatchKey) string {
	parts := []string{fmt.Sprintf("PentAGI tool execution batch in flow %d", flowID)}
	if key.taskID >= 0 {
		parts = append(parts, fmt.Sprintf("task %d", key.taskID))
	}
	if key.subtaskID >= 0 {
		parts = append(parts, fmt.Sprintf("subtask %d", key.subtaskID))
	}

	return strings.Join(parts, ", ")
}

func graphitiBatchScopeID(id int64) any {
	if id < 0 {
		return nil
	}

	return id
}

// truncateGraphitiBatchResult keeps the head and tail of a long tool result so
// several executions can share one 8k episode without losing the final state.
func truncateGraphitiBatchResult(result string, max int) string {
	if max <= 0 {
		max = defaultGraphitiBatchResultChars
	}
	if len(result) <= max {
		return result
	}

	head := max * 7 / 10
	tail := max - head
	safeHead := truncateUTF8(result, head)
	safeTail := strings.ToValidUTF8(result[len(result)-tail:], "")

	return safeHead +
		fmt.Sprintf("\n... [truncated: %d chars total, showing first %d + last %d] ...\n", len(result), head, tail) +
		safeTail
}

func truncateUTF8(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}

	return strings.ToValidUTF8(s[:max], "")
}
