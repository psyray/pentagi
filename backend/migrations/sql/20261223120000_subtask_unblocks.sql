-- +goose Up
-- +goose StatementBegin
-- Blocked track a credential-access/cracking subtask unlocks or the new
-- hypothesis it tests. Nullable: plans produced before this migration, or by a
-- model that omitted the field, stay usable and render without the element.
ALTER TABLE subtasks ADD COLUMN unblocks TEXT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE subtasks DROP COLUMN unblocks;
-- +goose StatementEnd
