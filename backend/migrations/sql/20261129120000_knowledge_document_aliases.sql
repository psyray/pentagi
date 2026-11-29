-- +goose Up
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS knowledge_documents_aliases_idx
ON knowledge_documents USING GIN ((metadata->'aliases'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS knowledge_documents_aliases_idx;
-- +goose StatementEnd
