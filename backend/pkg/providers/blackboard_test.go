package providers

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFlowBlackboard_ObservesDeduplicatesAndBounds(t *testing.T) {
	t.Parallel()

	board := newFlowBlackboard()
	assert.True(t, board.Observe("terminal", "10.0.0.5:80 open"))
	assert.False(t, board.Observe("terminal", "10.0.0.5:80 open"), "identical output is deduplicated")
	assert.True(t, board.Observe("file", "flag content"))

	summary := board.Summary(blackboardDefaultBytes)
	assert.Contains(t, summary, "terminal: 10.0.0.5:80 open")
	assert.Contains(t, summary, "file: flag content")

	for i := 0; i < blackboardMaxEntries+5; i++ {
		board.Observe("terminal", strings.Repeat("x", 20)+string(rune('a'+i)))
	}
	assert.Len(t, board.entries, blackboardMaxEntries)
	assert.LessOrEqual(t, len(board.Summary(120)), 400, "the summary stays bounded")
}

func TestFlowBlackboard_ContextInjection(t *testing.T) {
	t.Parallel()

	fp := newFlowProvider()
	base := "flow context"
	assert.Equal(t, base, fp.withBlackboardContext(base), "an empty board leaves the context unchanged")

	fp.flowBoard().Observe("terminal", "10.0.0.5:443 open")
	injected := fp.withBlackboardContext(base)
	assert.Contains(t, injected, base)
	assert.Contains(t, injected, "Flow blackboard")
	assert.Contains(t, injected, "10.0.0.5:443 open")
}
