package tools

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"pentagi/pkg/config"
	obs "pentagi/pkg/observability"

	"github.com/sirupsen/logrus"
)

func testMetaBudget(limits map[string]int) *metaBudget {
	return &metaBudget{
		limits: limits,
		counts: map[string]int{},
		advice: map[string]string{},
	}
}

func TestMetaBudget_DisabledOrNil(t *testing.T) {
	if newMetaBudget(nil) != nil {
		t.Fatal("nil config must disable the budget")
	}
	if newMetaBudget(&config.Config{MetaBudgetEnabled: false}) != nil {
		t.Fatal("disabled budget must be nil")
	}
	budget := newMetaBudget(&config.Config{
		MetaBudgetEnabled: true,
		MetaAdviceLimit:   10,
		MetaMemoryLimit:   10,
		MetaGraphitiLimit: 8,
		MetaGuideLimit:    8,
	})
	if budget == nil || budget.limits[AdviceToolName] != 10 ||
		budget.limits[GraphitiSearchToolName] != 8 {
		t.Fatalf("unexpected budget: %+v", budget)
	}
}

func TestMetaBudget_AdviceCacheAndLimit(t *testing.T) {
	budget := testMetaBudget(map[string]int{AdviceToolName: 2})
	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "advice answer", nil
	}

	first := json.RawMessage(`{"question":"How do I pivot?","message":"narration one"}`)
	handler := budget.wrap(AdviceToolName, AdviceToolName, first, next)
	if _, err := handler(context.Background(), AdviceToolName, first); err != nil {
		t.Fatal(err)
	}
	// Same technical payload, different narration: served from cache, no call.
	repeat := json.RawMessage(`{"question":"How do I  pivot?","message":"narration two"}`)
	again, err := budget.wrap(AdviceToolName, AdviceToolName, repeat, next)(context.Background(), AdviceToolName, repeat)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("cache must avoid the adviser call, got %d calls", calls.Load())
	}
	if !strings.Contains(again, "advice reused") {
		t.Fatalf("expected a cache marker, got %q", again)
	}

	// Two distinct payloads reach the cap; the next one is refused.
	for i := 0; i < 2; i++ {
		args := json.RawMessage(`{"question":"distinct ` + string(rune('a'+i)) + `"}`)
		if _, err := budget.wrap(AdviceToolName, AdviceToolName, args, next)(context.Background(), AdviceToolName, args); err != nil {
			t.Fatal(err)
		}
	}
	overflow := json.RawMessage(`{"question":"overflow"}`)
	result, err := budget.wrap(AdviceToolName, AdviceToolName, overflow, next)(context.Background(), AdviceToolName, overflow)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "Meta budget exhausted") {
		t.Fatalf("expected the budget message, got %q", result)
	}
	if calls.Load() != 2 {
		t.Fatalf("the refused calls must not reach the adviser, got %d calls", calls.Load())
	}
}

func TestMetaBudget_OtherToolLimit(t *testing.T) {
	budget := testMetaBudget(map[string]int{SearchInMemoryToolName: 1})
	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "memory", nil
	}
	handler := budget.wrap(SearchInMemoryToolName, SearchInMemoryToolName, json.RawMessage(`{}`), next)

	if _, err := handler(context.Background(), SearchInMemoryToolName, nil); err != nil {
		t.Fatal(err)
	}
	result, err := handler(context.Background(), SearchInMemoryToolName, nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("the second call must be refused, got %d calls", calls.Load())
	}
	if !strings.Contains(result, "Meta budget exhausted") {
		t.Fatalf("expected the budget message, got %q", result)
	}
}

func TestMetaBudget_UnlimitedTool(t *testing.T) {
	budget := testMetaBudget(map[string]int{SearchInMemoryToolName: 0})
	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "ok", nil
	}
	handler := budget.wrap(ReadSkillToolName, ReadSkillToolName, json.RawMessage(`{}`), next)
	for i := 0; i < 3; i++ {
		if _, err := handler(context.Background(), ReadSkillToolName, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("an uncapped tool must reach the handler, got %d calls", calls.Load())
	}
}

func TestMetaBudget_FlowCapAggregatesTools(t *testing.T) {
	budget := testMetaBudget(map[string]int{AdviceToolName: 10, SearchGuideToolName: 8})
	budget.flowLimit = 3
	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "ok", nil
	}

	tracked := []string{AdviceToolName, SearchGuideToolName, SearchInMemoryToolName}
	for i, name := range tracked {
		args := json.RawMessage(`{"question":"distinct ` + string(rune('a'+i)) + `"}`)
		if _, err := budget.wrap(name, name, args, next)(context.Background(), name, args); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("the aggregate must allow the first three calls, got %d", calls.Load())
	}

	// A fourth tracked tool, below its own cap, is refused by the flow cap.
	args := json.RawMessage(`{"query":"fourth"}`)
	result, err := budget.wrap(GraphitiSearchToolName, GraphitiSearchToolName, args, next)(context.Background(), GraphitiSearchToolName, args)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("the flow cap must refuse the fourth call, got %d calls", calls.Load())
	}
	if !strings.Contains(result, "Meta budget exhausted for the flow (4/3 meta calls)") {
		t.Fatalf("expected the flow budget message, got %q", result)
	}
}

func TestMetaBudget_FlowCapIgnoresEnricherReturn(t *testing.T) {
	budget := testMetaBudget(nil)
	budget.flowLimit = 1
	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "enriched", nil
	}

	// enricher_result is the enricher's return channel, not a new meta decision:
	// it must never consume the flow budget nor be refused by it.
	handler := budget.wrap(EnricherResultToolName, EnricherResultToolName, nil, next)
	for i := 0; i < 3; i++ {
		if _, err := handler(context.Background(), EnricherResultToolName, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("enricher_result must reach the handler, got %d calls", calls.Load())
	}
	if budget.flowCount != 0 {
		t.Fatalf("enricher_result must not consume the flow budget, got %d", budget.flowCount)
	}
}

func TestMetaBudget_FlowCapDisabled(t *testing.T) {
	budget := testMetaBudget(map[string]int{SearchInMemoryToolName: 10})
	budget.flowLimit = 0
	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "ok", nil
	}
	handler := budget.wrap(SearchInMemoryToolName, SearchInMemoryToolName, nil, next)
	for i := 0; i < 5; i++ {
		if _, err := handler(context.Background(), SearchInMemoryToolName, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 5 {
		t.Fatalf("a non-positive flow limit must be unlimited, got %d calls", calls.Load())
	}
}

func TestMetaBudget_HarnessAdviceBypassesFlowCap(t *testing.T) {
	budget := testMetaBudget(map[string]int{AdviceToolName: 1})
	budget.flowLimit = 1

	var calls atomic.Int32
	next := func(context.Context, string, json.RawMessage) (string, error) {
		calls.Add(1)
		return "harness answer", nil
	}

	first := json.RawMessage(`{"question":"model question"}`)
	if _, err := budget.wrap(AdviceToolName, AdviceToolName, first, next)(context.Background(), AdviceToolName, first); err != nil {
		t.Fatal(err)
	}

	for _, obs := range []string{
		ObservationNamePlanner,
		ObservationNameMentor,
		ObservationNameCompletionCritic,
		ObservationNameWatchdog,
	} {
		args := json.RawMessage(`{"question":"harness ` + obs + `"}`)
		result, err := budget.wrap(AdviceToolName, obs, args, next)(context.Background(), AdviceToolName, args)
		if err != nil {
			t.Fatal(err)
		}
		if result != "harness answer" {
			t.Fatalf("%s: expected the adviser answer, got %q", obs, result)
		}
	}

	if calls.Load() != 5 {
		t.Fatalf("expected 1 model and 4 harness calls, got %d", calls.Load())
	}
	if budget.flowCount != 1 {
		t.Fatalf("harness advice must not consume the flow budget, got %d", budget.flowCount)
	}
}

func TestExecutor_Execute_AppliesMetaBudget(t *testing.T) {
	obs.InitObserver(context.Background(), nil, nil, []logrus.Level{})
	var runs atomic.Int32
	ce := &customExecutor{
		flowID:     1,
		mlp:        &executorMsgLog{},
		tclp:       &executorToolCallLog{},
		replacer:   identityReplacer{},
		metaBudget: testMetaBudget(map[string]int{SearchInMemoryToolName: 1}),
		handlers: map[string]ExecutorHandler{
			SearchInMemoryToolName: func(context.Context, string, json.RawMessage) (string, error) {
				runs.Add(1)
				return "memory result", nil
			},
		},
	}
	args := mustJSON(map[string]any{
		"message":   "look in memory",
		"questions": []string{"which port is open?"},
	})
	first, err := ce.Execute(context.Background(), 1, "c1", SearchInMemoryToolName, SearchInMemoryToolName, "", args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, "memory result") {
		t.Fatalf("the first call must reach the handler, got %q", first)
	}
	second, err := ce.Execute(context.Background(), 1, "c2", SearchInMemoryToolName, SearchInMemoryToolName, "", args)
	if err != nil {
		t.Fatal(err)
	}
	if runs.Load() != 1 {
		t.Fatalf("the budget must stop the second call, got %d runs", runs.Load())
	}
	if !strings.Contains(second, "Meta budget exhausted") {
		t.Fatalf("expected the budget message, got %q", second)
	}
}
