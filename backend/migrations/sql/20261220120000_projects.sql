-- +goose Up
-- +goose StatementBegin
CREATE TABLE projects (
  id         BIGINT      PRIMARY KEY GENERATED ALWAYS AS IDENTITY,
  user_id    BIGINT      NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT        NOT NULL,
  color      TEXT        NULL,
  icon       TEXT        NULL,
  position   INT         NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,

  CONSTRAINT projects_user_name_unique UNIQUE (user_id, name),
  CONSTRAINT projects_name_not_empty CHECK (length(trim(name)) > 0)
);

CREATE INDEX projects_user_position_idx ON projects(user_id, position ASC, id ASC);
CREATE INDEX projects_user_id_idx ON projects(user_id);

CREATE TABLE project_flows (
  project_id BIGINT      NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  flow_id    BIGINT      NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,

  PRIMARY KEY (project_id, flow_id)
);

CREATE INDEX project_flows_flow_id_idx ON project_flows(flow_id);
CREATE INDEX project_flows_project_id_idx ON project_flows(project_id);

CREATE OR REPLACE TRIGGER update_projects_modified
  BEFORE UPDATE ON projects
  FOR EACH ROW EXECUTE PROCEDURE update_modified_column();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS project_flows;
DROP TABLE IF EXISTS projects;
-- +goose StatementEnd
