-- +goose Up
-- +goose StatementBegin
CREATE TABLE harness_events (
  id         BIGINT      PRIMARY KEY GENERATED ALWAYS AS IDENTITY,
  flow_id    BIGINT      NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
  task_id    BIGINT      NULL,
  subtask_id BIGINT      NULL,
  chain_id   BIGINT      NULL,
  agent_type TEXT        NOT NULL DEFAULT '',
  event_type TEXT        NOT NULL,
  detail     JSONB       NOT NULL DEFAULT '{}'::jsonb,
  created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,

  CONSTRAINT harness_events_non_empty CHECK (length(btrim(event_type)) > 0)
);

CREATE INDEX harness_events_flow_created_idx ON harness_events (flow_id, created_at ASC, id ASC);
CREATE INDEX harness_events_flow_type_idx ON harness_events (flow_id, event_type);
CREATE INDEX harness_events_subtask_idx ON harness_events (subtask_id, created_at ASC, id ASC) WHERE subtask_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS harness_events;
-- +goose StatementEnd
