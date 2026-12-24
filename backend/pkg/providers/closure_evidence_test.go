package providers

import (
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

func TestClosureEvidence_SolidEvidenceFromChain(t *testing.T) {
	t.Parallel()

	call := llms.ToolCall{
		ID: "call_1", Type: "function",
		FunctionCall: &llms.FunctionCall{
			Name: tools.FinalyToolName,
			Arguments: `{"success":true,"result":"done","message":"done",` +
				`"evidence":{"class":"flag","proof":"HTB{proof}","command":"cat /root/flag"}}`,
		},
	}
	chain := []llms.MessageContent{
		llms.TextParts(llms.ChatMessageTypeSystem, "system"),
		{Role: llms.ChatMessageTypeAI, Parts: []llms.ContentPart{call}},
	}

	evidence, ok := solidEvidenceFromChain(chain)
	require.True(t, ok)
	assert.Equal(t, "flag", evidence.Class)
	assert.Equal(t, "HTB{proof}", evidence.Proof)

	weak := llms.ToolCall{
		ID: "call_2", Type: "function",
		FunctionCall: &llms.FunctionCall{
			Name:      tools.FinalyToolName,
			Arguments: `{"success":true,"result":"done","message":"done","evidence":{"class":"flag"}}`,
		},
	}
	weakChain := []llms.MessageContent{
		llms.TextParts(llms.ChatMessageTypeSystem, "system"),
		{Role: llms.ChatMessageTypeAI, Parts: []llms.ContentPart{weak}},
	}
	_, ok = solidEvidenceFromChain(weakChain)
	assert.False(t, ok, "an evidence without a proof is not solid")
}

func TestClosureEvidence_StatePersistsPerSubtask(t *testing.T) {
	t.Parallel()

	subtask := int64(17)
	key := closureStateKey(nil, &subtask)
	state := closureState{CloseSignals: 2, CriticCalls: 1, LastRejection: "missing: proof"}
	ledger := newSubtaskLedgerAt(time.Hour, 0, time.Now())
	ledger.SaveClosureState(state)
	assert.Equal(t, state, ledger.ClosureState())

	cd := &closureDetector{enabled: true}
	cd.restoreState(state)
	assert.Equal(t, state, cd.snapshotState())
	assert.Equal(t, "subtask-17", key)
}

func TestClosureEvidence_ParseCompletionVerdictAndMissing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, completionComplete, parseCompletionVerdict(`{"completion":"complete"}`))
	assert.Equal(t, completionIncomplete, parseCompletionVerdict(`{"verdict":"incomplete"}`))
	assert.Equal(t, completionComplete, parseCompletionVerdict("All deliverables verified.\nCompletion: COMPLETE"))
	assert.Equal(t, completionIncomplete, parseCompletionVerdict("Gaps remain.\nCompletion: INCOMPLETE"))
	assert.Equal(t, completionUnknown, parseCompletionVerdict("I am not sure"))

	answer := "Missing: file /root/flag not read; user access not proven\nCompletion: INCOMPLETE"
	assert.Equal(t, "file /root/flag not read; user access not proven", parseCompletionMissing(answer))
}
