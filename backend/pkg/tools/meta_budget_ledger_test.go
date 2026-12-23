package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"pentagi/pkg/ledger"
)

func testLedgerFlow(flowLimit int, toolLimits map[string]int) *ledger.Flow {
	return ledger.NewFlow(ledger.FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     flowLimit,
		MetaToolLimits:    toolLimits,
		MetaFlowTools:     MetaFlowToolNames(),
	})
}

func TestMetaFlowToolNames(t *testing.T) {
	got := MetaFlowToolNames()
	want := []string{
		AdviceToolName,
		GraphitiSearchToolName,
		SearchEngagementsToolName,
		SearchGuideToolName,
		SearchInMemoryToolName,
		StoreGuideToolName,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected meta flow tool names: got %v, want %v", got, want)
	}

	// The returned slice must not alias the internal map keys.
	got[0] = "mutated"
	if again := MetaFlowToolNames(); !reflect.DeepEqual(again, want) {
		t.Fatalf("MetaFlowToolNames must return a fresh slice, got %v", again)
	}
}

func TestMetaBudgetLedger_FlowCapRefusalDoesNotConsumeTool(t *testing.T) {
	budget := testMetaBudget(map[string]int{
		SearchGuideToolName:    5,
		GraphitiSearchToolName: 5,
	})
	flow := testLedgerFlow(1, map[string]int{
		SearchGuideToolName:    5,
		GraphitiSearchToolName: 5,
	})
	ctx := ledger.WithFlow(context.Background(), flow)

	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "ok", nil
	}
	args := json.RawMessage(`{}`)

	result, err := budget.wrap(SearchGuideToolName, SearchGuideToolName, args, next)(ctx, SearchGuideToolName, args)
	if err != nil {
		t.Fatal(err)
	}
	wantNotice := "ok\n\n[meta budget notice: flow allowance spent (1/1), next meta call will be refused]"
	if result != wantNotice {
		t.Fatalf("expected the flow notice on the last allowed call, got %q", result)
	}

	snapshot := flow.Snapshot()
	if snapshot.MetaFlowCount != 1 || snapshot.MetaCounts[SearchGuideToolName] != 1 {
		t.Fatalf("unexpected flow counters after the allowed call: %+v", snapshot)
	}

	graphitiArgs := json.RawMessage(`{"query":"recent"}`)
	result, err = budget.wrap(GraphitiSearchToolName, GraphitiSearchToolName, graphitiArgs, next)(ctx, GraphitiSearchToolName, graphitiArgs)
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal := "Meta budget exhausted for the flow (2/1 meta calls). Act on the target: " +
		"run a command, read a file, test a credential, and reuse the advice, memory and guides you already have."
	if result != wantRefusal {
		t.Fatalf("expected the exact flow refusal, got %q", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("the flow refusal must not reach the handler, got %d calls", calls.Load())
	}

	snapshot = flow.Snapshot()
	if snapshot.MetaFlowCount != 1 {
		t.Fatalf("a flow refusal must not consume the flow allowance, got %d", snapshot.MetaFlowCount)
	}
	if snapshot.MetaCounts[GraphitiSearchToolName] != 0 {
		t.Fatalf("a flow refusal must not consume the per-tool allowance, got %d", snapshot.MetaCounts[GraphitiSearchToolName])
	}
	if budget.flowCount != 0 || len(budget.counts) != 0 {
		t.Fatalf("the fallback budget must stay untouched when a Flow is present: flow=%d counts=%v",
			budget.flowCount, budget.counts)
	}
}

func TestMetaBudgetLedger_ToolCapRefusalDoesNotConsumeFlow(t *testing.T) {
	budget := testMetaBudget(map[string]int{
		SearchGuideToolName:    1,
		GraphitiSearchToolName: 5,
	})
	flow := testLedgerFlow(10, map[string]int{
		SearchGuideToolName:    1,
		GraphitiSearchToolName: 5,
	})
	ctx := ledger.WithFlow(context.Background(), flow)

	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "ok", nil
	}
	args := json.RawMessage(`{}`)

	result, err := budget.wrap(SearchGuideToolName, SearchGuideToolName, args, next)(ctx, SearchGuideToolName, args)
	if err != nil {
		t.Fatal(err)
	}
	wantNotice := "ok\n\n[meta budget notice: search_guide allowance spent (1/1), next call will be refused]"
	if result != wantNotice {
		t.Fatalf("expected the exact tool notice on the last allowed call, got %q", result)
	}

	result, err = budget.wrap(SearchGuideToolName, SearchGuideToolName, args, next)(ctx, SearchGuideToolName, args)
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal := "Meta budget exhausted for search_guide (2/1 calls). Act on the target instead of " +
		"expanding the meta analysis."
	if result != wantRefusal {
		t.Fatalf("expected the exact tool refusal, got %q", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("the tool refusal must not reach the handler, got %d calls", calls.Load())
	}

	snapshot := flow.Snapshot()
	if snapshot.MetaFlowCount != 1 {
		t.Fatalf("a per-tool refusal must not consume the flow allowance, got %d", snapshot.MetaFlowCount)
	}
	if snapshot.MetaCounts[SearchGuideToolName] != 1 {
		t.Fatalf("a per-tool refusal must not increment the tool count, got %d", snapshot.MetaCounts[SearchGuideToolName])
	}

	// The flow allowance is still intact for an unrelated meta tool.
	graphitiArgs := json.RawMessage(`{"query":"recent"}`)
	result, err = budget.wrap(GraphitiSearchToolName, GraphitiSearchToolName, graphitiArgs, next)(ctx, GraphitiSearchToolName, graphitiArgs)
	if err != nil {
		t.Fatal(err)
	}
	if result != "ok" {
		t.Fatalf("an unrelated meta tool must still run, got %q", result)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected the unrelated call to reach the handler, got %d calls", calls.Load())
	}
	snapshot = flow.Snapshot()
	if snapshot.MetaFlowCount != 2 || snapshot.MetaCounts[GraphitiSearchToolName] != 1 {
		t.Fatalf("unexpected flow counters after the unrelated call: %+v", snapshot)
	}
}

func TestMetaBudgetLedger_BelowCapsPassThrough(t *testing.T) {
	budget := testMetaBudget(map[string]int{SearchInMemoryToolName: 5})
	flow := testLedgerFlow(5, map[string]int{SearchInMemoryToolName: 5})
	ctx := ledger.WithFlow(context.Background(), flow)

	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "ok", nil
	}

	handler := budget.wrap(SearchInMemoryToolName, SearchInMemoryToolName, nil, next)
	for i := 0; i < 2; i++ {
		result, err := handler(ctx, SearchInMemoryToolName, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result != "ok" {
			t.Fatalf("a call below every cap must pass through unchanged, got %q", result)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 handler calls, got %d", calls.Load())
	}
	snapshot := flow.Snapshot()
	if snapshot.MetaFlowCount != 2 || snapshot.MetaCounts[SearchInMemoryToolName] != 2 {
		t.Fatalf("unexpected flow counters below caps: %+v", snapshot)
	}
}

func TestMetaBudgetLedger_AdviceCacheHitDoesNotConsumeFlow(t *testing.T) {
	budget := testMetaBudget(map[string]int{AdviceToolName: 5})
	flow := testLedgerFlow(5, map[string]int{AdviceToolName: 5})
	ctx := ledger.WithFlow(context.Background(), flow)

	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "advice answer", nil
	}

	first := json.RawMessage(`{"question":"How do I pivot?","message":"narration one"}`)
	result, err := budget.wrap(AdviceToolName, AdviceToolName, first, next)(ctx, AdviceToolName, first)
	if err != nil {
		t.Fatal(err)
	}
	if result != "advice answer" {
		t.Fatalf("expected the adviser answer, got %q", result)
	}

	snapshot := flow.Snapshot()
	if snapshot.MetaFlowCount != 1 || snapshot.MetaCounts[AdviceToolName] != 1 {
		t.Fatalf("unexpected flow counters after the first advice: %+v", snapshot)
	}

	// Same technical payload, different narration: served from cache and must
	// not consume either the flow or the per-tool allowance.
	repeat := json.RawMessage(`{"question":"How do I  pivot?","message":"narration two"}`)
	result, err = budget.wrap(AdviceToolName, AdviceToolName, repeat, next)(ctx, AdviceToolName, repeat)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "advice reused") {
		t.Fatalf("expected a cache marker, got %q", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("the cache hit must not reach the adviser, got %d calls", calls.Load())
	}
	snapshot = flow.Snapshot()
	if snapshot.MetaFlowCount != 1 || snapshot.MetaCounts[AdviceToolName] != 1 {
		t.Fatalf("a cache hit must not consume the flow budget, got %+v", snapshot)
	}
}

func TestMetaBudgetLedger_FallbackWithoutFlowOrDisabled(t *testing.T) {
	t.Run("no flow in context", func(t *testing.T) {
		budget := testMetaBudget(map[string]int{SearchGuideToolName: 10})
		budget.flowLimit = 1

		var calls atomic.Int32
		next := func(context.Context, string, json.RawMessage) (string, error) {
			calls.Add(1)
			return "ok", nil
		}
		handler := budget.wrap(SearchGuideToolName, SearchGuideToolName, nil, next)
		ctx := context.Background()

		result, err := handler(ctx, SearchGuideToolName, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantNotice := "ok\n\n[meta budget notice: flow allowance spent (1/1), next meta call will be refused]"
		if result != wantNotice {
			t.Fatalf("expected the fallback flow notice, got %q", result)
		}

		result, err = handler(ctx, SearchGuideToolName, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantRefusal := "Meta budget exhausted for the flow (2/1 meta calls). Act on the target: " +
			"run a command, read a file, test a credential, and reuse the advice, memory and guides you already have."
		if result != wantRefusal {
			t.Fatalf("expected the fallback flow refusal, got %q", result)
		}
		if calls.Load() != 1 {
			t.Fatalf("the fallback refusal must not reach the handler, got %d calls", calls.Load())
		}
		if budget.flowCount != 1 {
			t.Fatalf("the fallback budget must count the allowed call, got %d", budget.flowCount)
		}
	})

	t.Run("disabled flow in context", func(t *testing.T) {
		flow := ledger.NewFlow(ledger.FlowConfig{
			MetaBudgetEnabled: false,
			MetaFlowLimit:     1,
			MetaToolLimits:    map[string]int{SearchGuideToolName: 1},
			MetaFlowTools:     MetaFlowToolNames(),
		})
		ctx := ledger.WithFlow(context.Background(), flow)

		budget := testMetaBudget(map[string]int{SearchGuideToolName: 10})
		budget.flowLimit = 1

		var calls atomic.Int32
		next := func(context.Context, string, json.RawMessage) (string, error) {
			calls.Add(1)
			return "ok", nil
		}
		handler := budget.wrap(SearchGuideToolName, SearchGuideToolName, nil, next)

		result, err := handler(ctx, SearchGuideToolName, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantNotice := "ok\n\n[meta budget notice: flow allowance spent (1/1), next meta call will be refused]"
		if result != wantNotice {
			t.Fatalf("expected the fallback flow notice, got %q", result)
		}

		result, err = handler(ctx, SearchGuideToolName, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantRefusal := "Meta budget exhausted for the flow (2/1 meta calls). Act on the target: " +
			"run a command, read a file, test a credential, and reuse the advice, memory and guides you already have."
		if result != wantRefusal {
			t.Fatalf("expected the fallback flow refusal, got %q", result)
		}
		if calls.Load() != 1 {
			t.Fatalf("the fallback refusal must not reach the handler, got %d calls", calls.Load())
		}
		if budget.flowCount != 1 {
			t.Fatalf("the fallback budget must remain active, got flowCount=%d", budget.flowCount)
		}
		snapshot := flow.Snapshot()
		if snapshot.MetaFlowCount != 0 || len(snapshot.MetaCounts) != 0 {
			t.Fatalf("a disabled flow must stay untouched, got %+v", snapshot)
		}
	})
}
