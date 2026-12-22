package converter

import (
	"pentagi/pkg/database"
	"pentagi/pkg/graph/model"
)

func ConvertProjectRow(row database.GetProjectRow) *model.Project {
	return &model.Project{
		ID:        row.ID,
		UserID:    row.UserID,
		Name:      row.Name,
		Color:     database.NullStringToPtrString(row.Color),
		Icon:      database.NullStringToPtrString(row.Icon),
		Position:  int(row.Position),
		FlowCount: int(row.FlowCount),
		CreatedAt: row.CreatedAt.Time,
		UpdatedAt: row.UpdatedAt.Time,
	}
}

func ConvertProjectsByUser(rows []database.GetProjectsByUserRow) []*model.Project {
	projects := make([]*model.Project, 0, len(rows))

	for _, row := range rows {
		projects = append(projects, &model.Project{
			ID:        row.ID,
			UserID:    row.UserID,
			Name:      row.Name,
			Color:     database.NullStringToPtrString(row.Color),
			Icon:      database.NullStringToPtrString(row.Icon),
			Position:  int(row.Position),
			FlowCount: int(row.FlowCount),
			CreatedAt: row.CreatedAt.Time,
			UpdatedAt: row.UpdatedAt.Time,
		})
	}

	return projects
}

// ConvertProjectsForFlows groups the caller's projects by flow id.
func ConvertProjectsForFlows(rows []database.GetProjectsForFlowsRow) map[int64][]*model.Project {
	projects := make(map[int64][]*model.Project)

	for _, row := range rows {
		projects[row.FlowID] = append(projects[row.FlowID], &model.Project{
			ID:        row.ID,
			UserID:    row.UserID,
			Name:      row.Name,
			Color:     database.NullStringToPtrString(row.Color),
			Icon:      database.NullStringToPtrString(row.Icon),
			Position:  int(row.Position),
			CreatedAt: row.CreatedAt.Time,
			UpdatedAt: row.UpdatedAt.Time,
		})
	}

	return projects
}
