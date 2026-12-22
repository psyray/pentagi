-- +goose Up
-- +goose StatementBegin
-- Parallel execution metadata of the plan: depends_on lists prerequisite subtask
-- IDs (NULL when none), parallel_group labels independent subtasks that may run
-- together. A plan without them stays sequential.
ALTER TABLE subtasks ADD COLUMN depends_on BIGINT[] NULL;
ALTER TABLE subtasks ADD COLUMN parallel_group TEXT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE subtasks DROP COLUMN parallel_group;
ALTER TABLE subtasks DROP COLUMN depends_on;
-- +goose StatementEnd
