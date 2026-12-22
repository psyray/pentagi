-- name: GetProjectsByUser :many
SELECT
  p.id, p.user_id, p.name, p.color, p.icon, p.position, p.created_at, p.updated_at,
  COALESCE((
    SELECT COUNT(*) FROM project_flows pf
    INNER JOIN flows f ON f.id = pf.flow_id
    WHERE pf.project_id = p.id AND f.deleted_at IS NULL
  ), 0)::bigint AS flow_count
FROM projects p
WHERE p.user_id = $1
ORDER BY p.position ASC, p.id ASC;

-- name: GetProject :one
SELECT
  p.id, p.user_id, p.name, p.color, p.icon, p.position, p.created_at, p.updated_at,
  COALESCE((
    SELECT COUNT(*) FROM project_flows pf
    INNER JOIN flows f ON f.id = pf.flow_id
    WHERE pf.project_id = p.id AND f.deleted_at IS NULL
  ), 0)::bigint AS flow_count
FROM projects p
WHERE p.id = $1 AND p.user_id = $2;

-- name: GetProjectsForFlows :many
SELECT p.id, p.user_id, p.name, p.color, p.icon, p.position, p.created_at, p.updated_at, pf.flow_id
FROM project_flows pf
INNER JOIN projects p ON p.id = pf.project_id
INNER JOIN flows f ON f.id = pf.flow_id
WHERE pf.flow_id = ANY(@flow_ids::BIGINT[]) AND p.user_id = @user_id AND f.deleted_at IS NULL
ORDER BY p.position ASC, p.id ASC;

-- name: CreateProject :one
INSERT INTO projects (user_id, name, color, icon, position)
VALUES (
  $1, $2, $3, $4,
  (SELECT COALESCE(MAX(position), -1) + 1 FROM projects WHERE user_id = $1)
)
RETURNING id, user_id, name, color, icon, position, created_at, updated_at;

-- name: UpdateProject :one
UPDATE projects
SET name = $1, color = $2, icon = $3
WHERE id = $4 AND user_id = $5
RETURNING id, user_id, name, color, icon, position, created_at, updated_at;

-- name: DeleteProject :execrows
DELETE FROM projects WHERE id = $1 AND user_id = $2;

-- name: CountUserProjectsByIDs :one
SELECT COUNT(*)::bigint FROM projects WHERE user_id = $1 AND id = ANY(@project_ids::BIGINT[]);

-- name: SetFlowProjects :exec
WITH deleted AS (
  DELETE FROM project_flows WHERE flow_id = $1
)
INSERT INTO project_flows (project_id, flow_id)
SELECT unnest(@project_ids::BIGINT[]), $1
ON CONFLICT DO NOTHING;

-- name: ReorderProjects :exec
UPDATE projects
SET position = input.ord - 1
FROM unnest(@project_ids::BIGINT[]) WITH ORDINALITY AS input(id, ord)
WHERE projects.id = input.id AND projects.user_id = @user_id;
