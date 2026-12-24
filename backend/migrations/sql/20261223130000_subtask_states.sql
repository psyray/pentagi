-- +goose Up
-- +goose StatementBegin
CREATE TABLE subtask_states (
  subtask_id BIGINT      PRIMARY KEY REFERENCES subtasks(id) ON DELETE CASCADE,
  state      JSONB       NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS subtask_states;
-- +goose StatementEnd
