-- name: CreateHarnessEvent :one
INSERT INTO harness_events (
  flow_id, task_id, subtask_id, chain_id, agent_type, event_type, detail
)
VALUES (
  $1, $2, $3, $4, $5, $6, $7
)
RETURNING id, flow_id, task_id, subtask_id, chain_id, agent_type, event_type, detail, created_at;

-- name: ListHarnessEventsByFlow :many
SELECT id, flow_id, task_id, subtask_id, chain_id, agent_type, event_type, detail, created_at
FROM harness_events
WHERE flow_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListHarnessEventsBySubtask :many
SELECT id, flow_id, task_id, subtask_id, chain_id, agent_type, event_type, detail, created_at
FROM harness_events
WHERE subtask_id = $1
ORDER BY created_at ASC, id ASC;

-- name: CountHarnessEventsByType :many
SELECT event_type, COUNT(*)::bigint AS count
FROM harness_events
WHERE flow_id = $1
GROUP BY event_type
ORDER BY event_type ASC;
