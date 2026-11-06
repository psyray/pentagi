-- +goose Up
-- +goose StatementBegin

-- Skills can be disabled for one flow without changing the instance-wide
-- configuration. This is the control arm of an A/B benchmark: the same box,
-- model and prompts, with no catalogue, no skill tools and no suggestions from
-- the legacy knowledge tools.
ALTER TABLE flows
  ADD COLUMN IF NOT EXISTS skills_enabled boolean NOT NULL DEFAULT true;

COMMENT ON COLUMN flows.skills_enabled IS
  'False disables the skill catalogue, skill tools and legacy skill suggestions for this flow.';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE flows DROP COLUMN IF EXISTS skills_enabled;
-- +goose StatementEnd
