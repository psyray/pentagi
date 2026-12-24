-- name: GetSubtaskState :one
SELECT subtask_id, state, updated_at FROM subtask_states WHERE subtask_id = $1;

-- name: UpsertSubtaskState :one
INSERT INTO subtask_states (subtask_id, state, updated_at) VALUES ($1, $2, now()) ON CONFLICT (subtask_id) DO UPDATE SET state = EXCLUDED.state, updated_at = now() RETURNING subtask_id, state, updated_at;

-- name: DeleteSubtaskState :exec
DELETE FROM subtask_states WHERE subtask_id = $1;
