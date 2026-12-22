-- name: CreateGraphitiOutboxMessage :one
INSERT INTO graphiti_outbox (
  flow_id, group_id, name, author, content, source_description, event_at
)
VALUES (
  $1, $2, $3, $4, $5, $6, $7
)
RETURNING id, flow_id, group_id, name, author, content, source_description, event_at, status, attempts, last_error, next_attempt_at, created_at, updated_at;

-- name: GetReadyGraphitiOutboxMessages :many
-- One head per group_id keeps the per-flow FIFO order: a failed head blocks the
-- messages behind it until its next_attempt_at is reached.
WITH heads AS (
  SELECT DISTINCT ON (group_id) *
  FROM graphiti_outbox
  WHERE status = 'pending'
  ORDER BY group_id, id ASC
)
SELECT id, flow_id, group_id, name, author, content, source_description, event_at, status, attempts, last_error, next_attempt_at, created_at, updated_at
FROM heads
WHERE next_attempt_at <= NOW()
ORDER BY id ASC
LIMIT $1;

-- name: DeleteGraphitiOutboxMessage :exec
DELETE FROM graphiti_outbox
WHERE id = $1;

-- name: FailGraphitiOutboxMessage :one
UPDATE graphiti_outbox
SET
  attempts = attempts + 1,
  last_error = $2,
  status = CASE WHEN attempts + 1 >= $3::int THEN 'dead' ELSE 'pending' END,
  next_attempt_at = CASE WHEN attempts + 1 >= $3::int THEN next_attempt_at ELSE $4 END
WHERE id = $1
RETURNING id, flow_id, group_id, name, author, content, source_description, event_at, status, attempts, last_error, next_attempt_at, created_at, updated_at;

-- name: GetGraphitiOutboxStats :one
SELECT
  COUNT(*) FILTER (WHERE status = 'pending')::bigint AS pending,
  COUNT(*) FILTER (WHERE status = 'dead')::bigint AS dead
FROM graphiti_outbox;
