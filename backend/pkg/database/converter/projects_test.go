package converter

import (
	"database/sql"
	"testing"
	"time"

	"pentagi/pkg/database"
	"pentagi/pkg/graph/model"

	"github.com/stretchr/testify/assert"
)

func strPtr(value string) *string {
	return &value
}

func TestConvertProjectsByUserMapsMetadata(t *testing.T) {
	created := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	updated := created.Add(time.Hour)
	rows := []database.GetProjectsByUserRow{{
		ID:        7,
		UserID:    3,
		Name:      "Acme",
		Color:     sql.NullString{String: "blue", Valid: true},
		Icon:      sql.NullString{String: "shield", Valid: true},
		Position:  2,
		CreatedAt: sql.NullTime{Time: created, Valid: true},
		UpdatedAt: sql.NullTime{Time: updated, Valid: true},
		FlowCount: 4,
	}}

	got := ConvertProjectsByUser(rows)

	assert.Equal(t, []*model.Project{{
		ID:        7,
		UserID:    3,
		Name:      "Acme",
		Color:     strPtr("blue"),
		Icon:      strPtr("shield"),
		Position:  2,
		FlowCount: 4,
		CreatedAt: created,
		UpdatedAt: updated,
	}}, got)
}

func TestConvertProjectsForFlowsGroupsByFlow(t *testing.T) {
	rows := []database.GetProjectsForFlowsRow{
		{ID: 1, FlowID: 10, Name: "A", Position: 0},
		{ID: 2, FlowID: 10, Name: "B", Position: 1},
		{ID: 1, FlowID: 11, Name: "A", Position: 0},
	}

	got := ConvertProjectsForFlows(rows)

	assert.Len(t, got[10], 2)
	assert.Equal(t, "A", got[10][0].Name)
	assert.Len(t, got[11], 1)
	assert.Nil(t, got[12])
}
