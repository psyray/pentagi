-- +goose Up
-- +goose StatementBegin
CREATE TABLE graphiti_outbox (
  id                 BIGINT      PRIMARY KEY GENERATED ALWAYS AS IDENTITY,
  flow_id            BIGINT      NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
  group_id           TEXT        NOT NULL,
  name               TEXT        NOT NULL,
  author             TEXT        NOT NULL,
  content            TEXT        NOT NULL,
  source_description TEXT        NOT NULL DEFAULT '',
  event_at           TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
  status             TEXT        NOT NULL DEFAULT 'pending',
  attempts           INT         NOT NULL DEFAULT 0,
  last_error         TEXT        NULL,
  next_attempt_at    TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,

  CONSTRAINT graphiti_outbox_status_check CHECK (status IN ('pending', 'dead')),
  CONSTRAINT graphiti_outbox_non_empty CHECK (length(btrim(group_id)) > 0 AND length(btrim(name)) > 0)
);

CREATE INDEX graphiti_outbox_ready_idx ON graphiti_outbox (status, next_attempt_at ASC, id ASC);
CREATE INDEX graphiti_outbox_group_idx ON graphiti_outbox (group_id, id ASC);
CREATE INDEX graphiti_outbox_flow_idx ON graphiti_outbox (flow_id);

CREATE OR REPLACE TRIGGER update_graphiti_outbox_modified
  BEFORE UPDATE ON graphiti_outbox
  FOR EACH ROW EXECUTE PROCEDURE update_modified_column();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS graphiti_outbox;
-- +goose StatementEnd
