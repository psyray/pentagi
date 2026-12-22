package graph

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeProjectNameTrimsAndValidates(t *testing.T) {
	name, err := normalizeProjectName("  Client Acme  ")
	require.NoError(t, err)
	assert.Equal(t, "Client Acme", name)

	_, err = normalizeProjectName("   ")
	assert.Error(t, err)

	_, err = normalizeProjectName(strings.Repeat("a", maxProjectNameLen+1))
	assert.Error(t, err)
}

func TestNormalizeProjectOptionOnlyAcceptsTheWhitelist(t *testing.T) {
	allowed := strPtrForTest("blue")
	color, err := normalizeProjectOption(allowed, allowedProjectColors, "color")
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "blue", Valid: true}, color)

	empty, err := normalizeProjectOption(strPtrForTest("  "), allowedProjectColors, "color")
	require.NoError(t, err)
	assert.False(t, empty.Valid)

	_, err = normalizeProjectOption(strPtrForTest("neon"), allowedProjectColors, "color")
	assert.Error(t, err)

	_, err = normalizeProjectOption(strPtrForTest("skull"), allowedProjectIcons, "icon")
	assert.Error(t, err)
}

func TestUniqueProjectIDsKeepsFirstOccurrence(t *testing.T) {
	assert.Equal(t, []int64{3, 1, 2}, uniqueProjectIDs([]int64{3, 1, 3, 2, 1}))
}

func strPtrForTest(value string) *string {
	return &value
}
