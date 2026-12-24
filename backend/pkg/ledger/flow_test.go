package ledger

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumeMeta_DisabledBudget_AllowsWithoutCounting(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: false,
		MetaFlowLimit:     1,
		MetaToolLimits:    map[string]int{"advice": 1},
		MetaFlowTools:     []string{"advice"},
	})

	assert.False(t, flow.MetaEnabled())

	for i := 0; i < 5; i++ {
		decision := flow.ConsumeMeta("advice")
		assert.True(t, decision.Allowed)
		assert.False(t, decision.Reached)
		assert.Equal(t, 0, decision.Count)
	}

	snapshot := flow.Snapshot()
	assert.Equal(t, 0, snapshot.MetaFlowCount)
	assert.Equal(t, 0, snapshot.MetaRefusals)
	assert.Empty(t, snapshot.MetaCounts)
}

func TestConsumeMeta_FlowCapIsRefusedFirst(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     2,
		MetaToolLimits:    map[string]int{"advice": 5, "search_guide": 5},
		MetaFlowTools:     []string{"advice", "search_guide"},
	})

	assert.True(t, flow.ConsumeMeta("advice").Allowed)
	assert.True(t, flow.ConsumeMeta("search_guide").Allowed)

	// The aggregate is spent: even a tool that still has per-tool room is refused.
	refused := flow.ConsumeMeta("advice")
	assert.False(t, refused.Allowed)
	assert.Equal(t, "flow", refused.Scope)
	assert.Equal(t, 3, refused.Count)
	assert.Equal(t, 2, refused.Limit)
	assert.False(t, refused.Reached)

	// A refusal must not increment the per-tool counter or the flow counter.
	snapshot := flow.Snapshot()
	assert.Equal(t, 2, snapshot.MetaFlowCount)
	assert.Equal(t, 1, snapshot.MetaRefusals)
	assert.Equal(t, map[string]int{"advice": 1, "search_guide": 1}, snapshot.MetaCounts)
}

func TestConsumeMeta_PerToolCap_DoesNotConsumeFlow(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     10,
		MetaToolLimits:    map[string]int{"advice": 1, "search_guide": 5},
		MetaFlowTools:     []string{"advice", "search_guide"},
	})

	first := flow.ConsumeMeta("advice")
	assert.True(t, first.Allowed)
	assert.True(t, first.Reached, "reaching the per-tool cap emits a notice")
	assert.Equal(t, "advice", first.Scope)
	assert.Equal(t, 1, first.Count)
	assert.Equal(t, 1, first.Limit)

	// advice is saturated: refused on the tool scope with the projected count.
	refused := flow.ConsumeMeta("advice")
	assert.False(t, refused.Allowed)
	assert.Equal(t, "advice", refused.Scope)
	assert.Equal(t, 2, refused.Count)
	assert.Equal(t, 1, refused.Limit)

	// The refusal did not consume the flow allowance: another meta tool still runs.
	other := flow.ConsumeMeta("search_guide")
	assert.True(t, other.Allowed)

	snapshot := flow.Snapshot()
	assert.Equal(t, 2, snapshot.MetaFlowCount, "only the two allowed calls charged the flow")
	assert.Equal(t, 1, snapshot.MetaRefusals)
	assert.Equal(t, 1, snapshot.MetaCounts["advice"])
	assert.Equal(t, 1, snapshot.MetaCounts["search_guide"])
}

func TestConsumeMeta_ReachedNotice_FlowWinsOverTool(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     1,
		MetaToolLimits:    map[string]int{"advice": 1},
		MetaFlowTools:     []string{"advice"},
	})

	decision := flow.ConsumeMeta("advice")
	assert.True(t, decision.Allowed)
	assert.True(t, decision.Reached)
	assert.Equal(t, "flow", decision.Scope, "the flow cap is reported before the per-tool cap")
	assert.Equal(t, 1, decision.Count)
	assert.Equal(t, 1, decision.Limit)
}

func TestConsumeMeta_NoCap_UnlimitedAndUntracked(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     0,
		MetaToolLimits:    map[string]int{"search_guide": 2},
		MetaFlowTools:     []string{"advice"},
	})

	// A capped tool outside the flow tools only charges its own counter.
	assert.True(t, flow.ConsumeMeta("search_guide").Allowed)
	assert.True(t, flow.ConsumeMeta("search_guide").Allowed)
	third := flow.ConsumeMeta("search_guide")
	assert.False(t, third.Allowed)
	assert.Equal(t, "search_guide", third.Scope)

	// A flow tool without a flow limit is never charged to the flow cap, and a
	// tool with neither a flow membership nor a per-tool cap is unlimited.
	for i := 0; i < 20; i++ {
		assert.True(t, flow.ConsumeMeta("advice").Allowed)
		assert.True(t, flow.ConsumeMeta("other_tool").Allowed)
	}

	snapshot := flow.Snapshot()
	assert.Equal(t, 20, snapshot.MetaFlowCount, "a flow tool still charges the flow counter when flowLimit<=0")
	assert.Equal(t, 1, snapshot.MetaRefusals)
	assert.Equal(t, map[string]int{"search_guide": 2}, snapshot.MetaCounts)
}

func TestRecordUsage_Accumulates(t *testing.T) {
	flow := NewFlow(FlowConfig{})

	flow.RecordUsage(Usage{Input: 10, Output: 5, CacheRead: 3, CacheWrite: 2, CostInput: 0.5, CostOutput: 0.25})
	flow.RecordUsage(Usage{Input: 20, Output: 7, CacheRead: 4, CacheWrite: 1, CostInput: 0.5, CostOutput: 0.75})

	snapshot := flow.Snapshot()
	assert.Equal(t, int64(30), snapshot.TokensIn)
	assert.Equal(t, int64(12), snapshot.TokensOut)
	assert.Equal(t, int64(7), snapshot.CacheRead)
	assert.Equal(t, int64(3), snapshot.CacheWrite)
	assert.InDelta(t, 1.0, snapshot.CostInput, 1e-9)
	assert.InDelta(t, 1.0, snapshot.CostOutput, 1e-9)
}

func TestClaim_IdempotentFirstOwnerWins(t *testing.T) {
	flow := NewFlow(FlowConfig{})

	first := flow.Claim("host", "10.0.0.1", "agent-a")
	assert.Equal(t, "agent-a", first.Owner)

	again := flow.Claim("host", "10.0.0.1", "agent-b")
	assert.Equal(t, "agent-a", again.Owner, "the first owner wins")

	// Same value but a different kind is a distinct key.
	otherKind := flow.Claim("cred", "10.0.0.1", "agent-c")
	assert.Equal(t, "agent-c", otherKind.Owner)

	assert.Equal(t, []Claim{
		{Kind: "cred", Value: "10.0.0.1", Owner: "agent-c"},
		{Kind: "host", Value: "10.0.0.1", Owner: "agent-a"},
	}, flow.Claims())
}

func TestClaims_SortedByKindThenValue(t *testing.T) {
	flow := NewFlow(FlowConfig{})

	flow.Claim("host", "b", "o1")
	flow.Claim("host", "a", "o2")
	flow.Claim("cred", "z", "o3")

	assert.Equal(t, []Claim{
		{Kind: "cred", Value: "z", Owner: "o3"},
		{Kind: "host", Value: "a", Owner: "o2"},
		{Kind: "host", Value: "b", Owner: "o1"},
	}, flow.Claims())
}

func TestDeadEnds_NormalizeSeedFind(t *testing.T) {
	flow := NewFlow(FlowConfig{})

	flow.SeedDeadEnds(7, []DeadEndEntry{
		{Title: "Password   Spray Failed", Description: "No lockout, but no creds"},
		{Title: "short", Description: "too short to be a fingerprint"},
	})
	flow.RememberDeadEnd(7, "SMB relay blocked", "Requires signing")

	assert.Equal(t, 2, flow.DeadEndCount(), "short titles are ignored")

	// Same hypothesis, different casing and whitespace, must match the stored title.
	title, ok := flow.FindDeadEnd(7, "  password spray failed ", "no lockout,   but no creds")
	require.True(t, ok)
	assert.Equal(t, "Password   Spray Failed", title)

	title, ok = flow.FindDeadEnd(7, "smb relay blocked", "REQUIRES SIGNING")
	require.True(t, ok)
	assert.Equal(t, "SMB relay blocked", title)

	// A different task id has its own registry.
	_, ok = flow.FindDeadEnd(8, "password spray failed", "no lockout, but no creds")
	assert.False(t, ok)

	_, ok = flow.FindDeadEnd(7, "short", "too short to be a fingerprint")
	assert.False(t, ok)

	_, ok = flow.FindDeadEnd(7, "password spray failed", "a different description")
	assert.False(t, ok)
}

func TestDeadEnds_DuplicateDoesNotInflateCount(t *testing.T) {
	flow := NewFlow(FlowConfig{})

	flow.RememberDeadEnd(1, "OpenSSL Heartbleed probe", "no reply")
	flow.RememberDeadEnd(1, "openssl   heartbleed probe", "NO REPLY")

	assert.Equal(t, 1, flow.DeadEndCount())
}

func TestSnapshot_IsImmutable(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     5,
		MetaToolLimits:    map[string]int{"advice": 5},
		MetaFlowTools:     []string{"advice"},
	})
	flow.ConsumeMeta("advice")
	flow.Claim("host", "10.0.0.1", "agent-a")
	flow.RememberDeadEnd(1, "Some dead end hypothesis", "description")

	snapshot := flow.Snapshot()

	// Mutating the snapshot must not affect the ledger.
	snapshot.MetaCounts["advice"] = 999
	snapshot.MetaCounts["injected"] = 1
	snapshot.Claims[0].Owner = "tampered"

	fresh := flow.Snapshot()
	assert.Equal(t, 1, fresh.MetaCounts["advice"])
	_, injected := fresh.MetaCounts["injected"]
	assert.False(t, injected)
	assert.Equal(t, "agent-a", fresh.Claims[0].Owner)

	// The snapshot must be JSON serializable with no internal pointers.
	data, err := json.Marshal(snapshot)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"meta_flow_count":1`)
}

func TestContextHelpers(t *testing.T) {
	assert.Nil(t, FlowFromContext(nil))
	assert.Nil(t, FlowFromContext(context.Background()))

	flow := NewFlow(FlowConfig{})
	ctx := WithFlow(context.Background(), flow)
	assert.Same(t, flow, FlowFromContext(ctx))

	// A nil flow leaves the context unchanged.
	base := context.Background()
	assert.Equal(t, base, WithFlow(base, nil))
}

func TestNilFlow_IsSafe(t *testing.T) {
	var flow *Flow

	assert.False(t, flow.MetaEnabled())
	assert.True(t, flow.ConsumeMeta("advice").Allowed)
	flow.RecordUsage(Usage{Input: 1})
	assert.Equal(t, Claim{Kind: "k", Value: "v", Owner: "o"}, flow.Claim("k", "v", "o"))
	assert.Nil(t, flow.Claims())
	flow.SeedDeadEnds(1, []DeadEndEntry{{Title: "Long enough title here", Description: "d"}})
	flow.RememberDeadEnd(1, "Long enough title here", "d")
	_, ok := flow.FindDeadEnd(1, "Long enough title here", "d")
	assert.False(t, ok)
	assert.Equal(t, 0, flow.DeadEndCount())
	assert.Equal(t, FlowSnapshot{}, flow.Snapshot())
}

func TestConcurrency_MutexSafe(t *testing.T) {
	flow := NewFlow(FlowConfig{
		MetaBudgetEnabled: true,
		MetaFlowLimit:     200,
		MetaToolLimits:    map[string]int{"advice": 200},
		MetaFlowTools:     []string{"advice"},
	})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			flow.ConsumeMeta("advice")
			flow.RecordUsage(Usage{Input: 1, Output: 1})
			flow.Claim("host", "10.0.0.1", "owner")
			flow.RememberDeadEnd(1, "Concurrent dead end hypothesis", "shared")
			_ = flow.Snapshot()
			_ = flow.Claims()
			_ = flow.DeadEndCount()
		}(i)
	}
	wg.Wait()

	snapshot := flow.Snapshot()
	assert.Equal(t, int64(50), snapshot.TokensIn)
	assert.Equal(t, 50, snapshot.MetaFlowCount)
	assert.Equal(t, 1, snapshot.DeadEnds)
	assert.Len(t, snapshot.Claims, 1)
}
