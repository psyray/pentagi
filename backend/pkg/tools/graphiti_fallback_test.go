package tools

import (
	"context"
	"encoding/json"
	"testing"

	"pentagi/pkg/database"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type graphitiFallbackQuerier struct {
	database.Querier
	calls []database.Toolcall
}

func (q graphitiFallbackQuerier) GetFlowToolcalls(context.Context, int64) ([]database.Toolcall, error) {
	return q.calls, nil
}

func TestGraphitiSearch_LocalRecentFallback(t *testing.T) {
	t.Parallel()

	tool := NewGraphitiSearchTool(1, nil, nil, "flow-1", nil, graphitiFallbackQuerier{calls: []database.Toolcall{{
		Name:   TerminalToolName,
		Args:   json.RawMessage(`{"input":"nmap -p- 10.0.0.5"}`),
		Result: "80/tcp open http, 443/tcp open https",
	}}})
	search, ok := tool.(*graphitiSearchTool)
	require.True(t, ok)

	matched := search.recentLocalContext(context.Background(), "which port on 10.0.0.5")
	require.NotEmpty(t, matched)
	assert.Contains(t, matched, "Local recent history fallback")
	assert.Contains(t, matched, "10.0.0.5")
	assert.Contains(t, matched, "80/tcp open http")

	assert.Empty(t, search.recentLocalContext(context.Background(), "kerberos domain"), "no match yields no noise")

	withFallback := search.appendRecentFallback(context.Background(), "10.0.0.5", "graphiti answer")
	assert.Contains(t, withFallback, "graphiti answer")
	assert.Contains(t, withFallback, "Local recent history fallback")
}
