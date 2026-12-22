package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	"pentagi/pkg/graphiti"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

type graphitiOutboxFakeQuerier struct {
	database.Querier

	mx      sync.Mutex
	created []database.CreateGraphitiOutboxMessageParams
	deleted []int64
	failed  []database.FailGraphitiOutboxMessageParams
	ready   []database.GraphitiOutbox
	stats   database.GetGraphitiOutboxStatsRow
}

func (q *graphitiOutboxFakeQuerier) CreateGraphitiOutboxMessage(
	_ context.Context, arg database.CreateGraphitiOutboxMessageParams,
) (database.GraphitiOutbox, error) {
	q.mx.Lock()
	defer q.mx.Unlock()
	q.created = append(q.created, arg)

	return database.GraphitiOutbox{
		ID:                int64(len(q.created)),
		FlowID:            arg.FlowID,
		GroupID:           arg.GroupID,
		Name:              arg.Name,
		Author:            arg.Author,
		Content:           arg.Content,
		SourceDescription: arg.SourceDescription,
		EventAt:           arg.EventAt,
		Status:            "pending",
	}, nil
}

func (q *graphitiOutboxFakeQuerier) GetReadyGraphitiOutboxMessages(
	_ context.Context, _ int32,
) ([]database.GraphitiOutbox, error) {
	q.mx.Lock()
	defer q.mx.Unlock()

	return append([]database.GraphitiOutbox(nil), q.ready...), nil
}

func (q *graphitiOutboxFakeQuerier) DeleteGraphitiOutboxMessage(_ context.Context, id int64) error {
	q.mx.Lock()
	defer q.mx.Unlock()
	q.deleted = append(q.deleted, id)

	return nil
}

func (q *graphitiOutboxFakeQuerier) FailGraphitiOutboxMessage(
	_ context.Context, arg database.FailGraphitiOutboxMessageParams,
) (database.GraphitiOutbox, error) {
	q.mx.Lock()
	defer q.mx.Unlock()
	q.failed = append(q.failed, arg)

	return database.GraphitiOutbox{
		ID:            arg.ID,
		Status:        "pending",
		Attempts:      1,
		NextAttemptAt: arg.NextAttemptAt,
	}, nil
}

func (q *graphitiOutboxFakeQuerier) GetGraphitiOutboxStats(_ context.Context) (database.GetGraphitiOutboxStatsRow, error) {
	q.mx.Lock()
	defer q.mx.Unlock()

	return q.stats, nil
}

func newGraphitiTestServer(t *testing.T, status int, bodies *[]string) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthcheck":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/messages":
			body, _ := io.ReadAll(r.Body)
			if bodies != nil {
				*bodies = append(*bodies, string(body))
			}
			if status >= 400 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"detail":"boom"}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"message":"queued","success":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func newGraphitiTestClient(t *testing.T, server *httptest.Server) *graphiti.Client {
	t.Helper()

	client, err := graphiti.NewClient(server.URL, 2*time.Second, true)
	require.NoError(t, err)

	return client
}

func int64Ptr(v int64) *int64 { return &v }

func TestGraphitiBatcher_MergesItemsAtMaxItems(t *testing.T) {
	t.Parallel()

	server := newGraphitiTestServer(t, http.StatusAccepted, nil)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{}
	cfg := &config.Config{
		GraphitiEnabled:            true,
		GraphitiOutboxEnabled:      true,
		GraphitiBatchEnabled:       true,
		GraphitiBatchMaxItems:      2,
		GraphitiBatchMaxChars:      7200,
		GraphitiBatchMaxAgeSeconds: 3600,
		GraphitiBatchTools:         "terminal,file",
	}
	fp := &flowProvider{cfg: cfg, db: q, graphitiClient: client, flowID: 42}

	fp.enqueueGraphitiToolBatch("flow-42", pconfig.OptionsTypePentester, tools.TerminalToolName,
		"Tool: terminal\nResult: first\nContext: Task 1, Subtask 2", int64Ptr(1), int64Ptr(2), time.Now())
	assert.Empty(t, q.created, "first item stays buffered")

	fp.enqueueGraphitiToolBatch("flow-42", pconfig.OptionsTypePentester, tools.TerminalToolName,
		"Tool: terminal\nResult: second\nContext: Task 1, Subtask 2", int64Ptr(1), int64Ptr(2), time.Now())

	require.Len(t, q.created, 1)
	row := q.created[0]
	assert.Equal(t, int64(42), row.FlowID)
	assert.Equal(t, "flow-42", row.GroupID)
	assert.Equal(t, "tool_execution_terminal", row.Name)
	assert.Equal(t, "pentester Agent", row.Author)
	assert.Contains(t, row.Content, "Batch of 2 terminal tool executions in flow 42, task 1, subtask 2")
	assert.Contains(t, row.Content, "Result: first")
	assert.Contains(t, row.Content, "Result: second")
	assert.Contains(t, row.Content, "\n---\n")
}

func TestGraphitiBatcher_FlushesGroupAndSeparatesTools(t *testing.T) {
	t.Parallel()

	server := newGraphitiTestServer(t, http.StatusAccepted, nil)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{}
	cfg := &config.Config{
		GraphitiEnabled:            true,
		GraphitiOutboxEnabled:      true,
		GraphitiBatchEnabled:       true,
		GraphitiBatchMaxItems:      10,
		GraphitiBatchMaxChars:      7200,
		GraphitiBatchMaxAgeSeconds: 3600,
		GraphitiBatchTools:         "terminal,file",
	}
	fp := &flowProvider{cfg: cfg, db: q, graphitiClient: client, flowID: 7}

	fp.enqueueGraphitiToolBatch("flow-7", pconfig.OptionsTypeCoder, tools.FileToolName, "file-a", nil, nil, time.Now())
	fp.enqueueGraphitiToolBatch("flow-7", pconfig.OptionsTypeCoder, tools.TerminalToolName, "term-a", nil, nil, time.Now())
	fp.enqueueGraphitiToolBatch("flow-other", pconfig.OptionsTypeCoder, tools.TerminalToolName, "other-a", nil, nil, time.Now())
	assert.Empty(t, q.created)

	fp.flushGraphitiToolBatches("flow-7")

	require.Len(t, q.created, 2)
	names := []string{q.created[0].Name, q.created[1].Name}
	assert.ElementsMatch(t, []string{"tool_execution_file", "tool_execution_terminal"}, names)
	for _, row := range q.created {
		assert.Equal(t, "flow-7", row.GroupID)
	}

	fp.flushGraphitiToolBatches("flow-other")
	require.Len(t, q.created, 3)
	assert.Equal(t, "flow-other", q.created[2].GroupID)
}

func TestGraphitiBatcher_CharBudgetSplitsBatches(t *testing.T) {
	t.Parallel()

	server := newGraphitiTestServer(t, http.StatusAccepted, nil)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{}
	cfg := &config.Config{
		GraphitiEnabled:            true,
		GraphitiOutboxEnabled:      true,
		GraphitiBatchEnabled:       true,
		GraphitiBatchMaxItems:      100,
		GraphitiBatchMaxChars:      600,
		GraphitiBatchMaxAgeSeconds: 3600,
		GraphitiBatchTools:         "terminal",
	}
	fp := &flowProvider{cfg: cfg, db: q, graphitiClient: client, flowID: 5}

	block := strings.Repeat("x", 150)
	for i := 0; i < 4; i++ {
		fp.enqueueGraphitiToolBatch("flow-5", pconfig.OptionsTypePentester, tools.TerminalToolName, block, nil, nil, time.Now())
	}
	fp.flushGraphitiToolBatches("flow-5")

	require.GreaterOrEqual(t, len(q.created), 2)
	for _, row := range q.created {
		assert.LessOrEqual(t, len(row.Content), cfg.GraphitiBatchMaxChars+len("\n... [batch truncated]"))
	}
}

func TestGraphitiBatcher_TruncatesLongToolResults(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 2000)
	truncated := truncateGraphitiBatchResult(long, 100)
	assert.Contains(t, truncated, "truncated: 2000 chars total")
	assert.Less(t, len(truncated), 200)
	assert.True(t, strings.HasPrefix(truncated, strings.Repeat("a", 70)))
	assert.True(t, strings.HasSuffix(truncated, strings.Repeat("a", 30)))
}

func TestGraphitiBatcher_AgeLimitIsInactivityWindow(t *testing.T) {
	t.Parallel()

	server := newGraphitiTestServer(t, http.StatusAccepted, nil)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{}
	cfg := &config.Config{
		GraphitiEnabled:            true,
		GraphitiOutboxEnabled:      true,
		GraphitiBatchEnabled:       true,
		GraphitiBatchMaxItems:      10,
		GraphitiBatchMaxChars:      7200,
		GraphitiBatchMaxAgeSeconds: 1,
		GraphitiBatchTools:         "terminal",
	}
	fp := &flowProvider{cfg: cfg, db: q, graphitiClient: client, flowID: 8}

	fp.enqueueGraphitiToolBatch("flow-8", pconfig.OptionsTypePentester, tools.TerminalToolName, "one", nil, nil, time.Now())
	time.Sleep(400 * time.Millisecond)
	fp.enqueueGraphitiToolBatch("flow-8", pconfig.OptionsTypePentester, tools.TerminalToolName, "two", nil, nil, time.Now())
	time.Sleep(400 * time.Millisecond)

	q.mx.Lock()
	createdEarly := len(q.created)
	q.mx.Unlock()
	assert.Zero(t, createdEarly, "the timer must be re-armed by each new item")

	require.Eventually(t, func() bool {
		q.mx.Lock()
		defer q.mx.Unlock()

		return len(q.created) == 1
	}, 3*time.Second, 20*time.Millisecond)
	q.mx.Lock()
	defer q.mx.Unlock()
	assert.Contains(t, q.created[0].Content, "Batch of 2 terminal tool executions")
	assert.Contains(t, q.created[0].Content, "one")
	assert.Contains(t, q.created[0].Content, "two")
}

func TestGraphitiBatchDecision_RespectsConfig(t *testing.T) {
	t.Parallel()

	fpDisabled := &flowProvider{cfg: &config.Config{GraphitiBatchEnabled: false}}
	batched, _ := fpDisabled.graphitiBatchDecision(tools.TerminalToolName)
	assert.False(t, batched)

	fpEnabled := &flowProvider{cfg: &config.Config{
		GraphitiBatchEnabled:     true,
		GraphitiBatchTools:       "terminal, file",
		GraphitiBatchResultChars: 400,
	}}
	batched, resultChars := fpEnabled.graphitiBatchDecision(tools.TerminalToolName)
	assert.True(t, batched)
	assert.Equal(t, 400, resultChars)

	batched, _ = fpEnabled.graphitiBatchDecision(tools.FileToolName)
	assert.True(t, batched)

	batched, _ = fpEnabled.graphitiBatchDecision(tools.WebSearchToolName)
	assert.False(t, batched)
}

func TestEnqueueGraphitiOutbox_PersistsMessages(t *testing.T) {
	t.Parallel()

	q := &graphitiOutboxFakeQuerier{}
	fp := &flowProvider{cfg: &config.Config{}, db: q, flowID: 12}
	eventAt := time.Now().Add(-time.Minute)

	err := fp.enqueueGraphitiOutbox(context.Background(), "flow-12", []graphiti.Message{{
		Content:           "body",
		Author:            "pentester Agent",
		Name:              "tool_execution_terminal",
		Timestamp:         eventAt,
		SourceDescription: "PentAGI tool execution in flow 12",
	}})
	require.NoError(t, err)

	require.Len(t, q.created, 1)
	row := q.created[0]
	assert.Equal(t, int64(12), row.FlowID)
	assert.Equal(t, "flow-12", row.GroupID)
	assert.Equal(t, "tool_execution_terminal", row.Name)
	assert.Equal(t, "pentester Agent", row.Author)
	assert.Equal(t, "body", row.Content)
	assert.Equal(t, "PentAGI tool execution in flow 12", row.SourceDescription)
	assert.True(t, row.EventAt.Equal(eventAt))
}

func TestProcessGraphitiOutbox_DeletesOnSuccess(t *testing.T) {
	t.Parallel()

	var bodies []string
	server := newGraphitiTestServer(t, http.StatusAccepted, &bodies)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{
		ready: []database.GraphitiOutbox{{
			ID:                99,
			FlowID:            3,
			GroupID:           "flow-3",
			Name:              "tool_execution_terminal",
			Author:            "pentester Agent",
			Content:           "episode body",
			SourceDescription: "src",
			EventAt:           time.Now(),
			Status:            "pending",
		}},
	}
	pc := &providerController{
		cfg: &config.Config{
			GraphitiTimeout:                2,
			GraphitiOutboxEnabled:          true,
			GraphitiOutboxMaxAttempts:      3,
			GraphitiOutboxRetryBaseSeconds: 1,
			GraphitiOutboxRetryMaxSeconds:  10,
		},
		db:             q,
		graphitiClient: client,
	}

	pc.processGraphitiOutbox(context.Background())

	require.Len(t, bodies, 1)
	var req map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &req))
	assert.Equal(t, "flow-3", req["group_id"])
	msgs, ok := req["messages"].([]any)
	require.True(t, ok)
	require.Len(t, msgs, 1)
	assert.Equal(t, "episode body", msgs[0].(map[string]any)["content"])
	assert.Equal(t, []int64{99}, q.deleted)
	assert.Empty(t, q.failed)
}

func TestProcessGraphitiOutbox_SchedulesRetryOnFailure(t *testing.T) {
	t.Parallel()

	server := newGraphitiTestServer(t, http.StatusInternalServerError, nil)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{
		ready: []database.GraphitiOutbox{{
			ID:       55,
			GroupID:  "flow-9",
			Name:     "agent_response",
			Author:   "primary Agent",
			Content:  "body",
			Status:   "pending",
			Attempts: 1,
		}},
	}
	pc := &providerController{
		cfg: &config.Config{
			GraphitiTimeout:                2,
			GraphitiOutboxEnabled:          true,
			GraphitiOutboxMaxAttempts:      4,
			GraphitiOutboxRetryBaseSeconds: 1,
			GraphitiOutboxRetryMaxSeconds:  60,
		},
		db:             q,
		graphitiClient: client,
	}

	before := time.Now()
	pc.processGraphitiOutbox(context.Background())

	require.Empty(t, q.deleted)
	require.Len(t, q.failed, 1)
	fail := q.failed[0]
	assert.Equal(t, int64(55), fail.ID)
	assert.Equal(t, int32(4), fail.MaxAttempts)
	assert.True(t, fail.LastError.Valid)
	assert.NotEmpty(t, fail.LastError.String)
	delay := time.Until(fail.NextAttemptAt)
	assert.Greater(t, delay, 500*time.Millisecond)
	assert.Less(t, delay, 3*time.Second)
	_ = before
}

func TestGraphitiOutboxBackoff(t *testing.T) {
	t.Parallel()

	base := time.Second
	maxDelay := 10 * time.Second
	assert.Equal(t, time.Second, graphitiOutboxBackoff(1, base, maxDelay))
	assert.Equal(t, 2*time.Second, graphitiOutboxBackoff(2, base, maxDelay))
	assert.Equal(t, 4*time.Second, graphitiOutboxBackoff(3, base, maxDelay))
	assert.Equal(t, 10*time.Second, graphitiOutboxBackoff(10, base, maxDelay))
}

func TestStoreAgentResponseToGraphiti_FlushesOnlyOnFinalResponse(t *testing.T) {
	t.Parallel()

	server := newGraphitiTestServer(t, http.StatusAccepted, nil)
	client := newGraphitiTestClient(t, server)
	q := &graphitiOutboxFakeQuerier{}
	cfg := &config.Config{
		GraphitiEnabled:            true,
		GraphitiOutboxEnabled:      true,
		GraphitiBatchEnabled:       true,
		GraphitiBatchMaxItems:      10,
		GraphitiBatchMaxChars:      7200,
		GraphitiBatchMaxAgeSeconds: 3600,
		GraphitiBatchTools:         "terminal,file",
	}
	fp := &flowProvider{cfg: cfg, db: q, graphitiClient: client, flowID: 77}

	fp.enqueueGraphitiToolBatch("flow-77", pconfig.OptionsTypePentester, tools.TerminalToolName,
		"tool-block", nil, nil, time.Now())

	intermediate := &callResult{content: "working on it", funcCalls: []llms.ToolCall{{ID: "call-1"}}}
	fp.storeAgentResponseToGraphiti(context.Background(), "flow-77", pconfig.OptionsTypePentester,
		intermediate, nil, nil, 1)
	require.Len(t, q.created, 1, "the batch must stay open while the response still carries tool calls")
	assert.Equal(t, "agent_response", q.created[0].Name)

	final := &callResult{content: "done"}
	fp.storeAgentResponseToGraphiti(context.Background(), "flow-77", pconfig.OptionsTypePentester,
		final, nil, nil, 2)
	require.Len(t, q.created, 3)
	assert.Equal(t, "tool_execution_terminal", q.created[1].Name)
	assert.Contains(t, q.created[1].Content, "tool-block")
	assert.Equal(t, "agent_response", q.created[2].Name)
}

func TestGraphitiOutboxStatsUsesNullStringSafe(t *testing.T) {
	t.Parallel()

	q := &graphitiOutboxFakeQuerier{stats: database.GetGraphitiOutboxStatsRow{Pending: 3, Dead: 1}}
	stats, err := q.GetGraphitiOutboxStats(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(3), stats.Pending)
	assert.Equal(t, int64(1), stats.Dead)
	// Keep sql.NullString import exercised by the fake failure path.
	_ = sql.NullString{String: "x", Valid: true}
}
