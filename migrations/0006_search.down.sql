-- 0006 search: drop the expression GIN index (issue 011; ADR 0004).
DROP INDEX IF EXISTS model_search_idx;
