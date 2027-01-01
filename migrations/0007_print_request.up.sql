-- 0007 print_request: the print queue (roadmap 015; ARCHITECTURE §4,
-- §8). A request is "someone wants this model printed"; the status
-- state machine (requested → scheduled → printed; cancelled is
-- terminal) is enforced in the service layer (internal/queue), not by
-- triggers — the CHECK below is the backstop.
--
-- Version 0006 is the search index (issue 011, open PR #55) and stays
-- reserved for it: this migration must merge after that PR (the PR
-- merging later carries the higher number — docs/GUIDELINES.md).

CREATE TABLE print_request (
	id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	model_id       bigint NOT NULL REFERENCES model(id),
	person_id      bigint NOT NULL REFERENCES person(id),
	status         text NOT NULL CHECK (status IN ('requested', 'scheduled', 'printed', 'cancelled')),
	requested_at   timestamptz NOT NULL DEFAULT now(),
	scheduled_at   timestamptz, -- set when a request moves to scheduled
	printed_at     timestamptz, -- set when a request moves to printed
	cancelled_at   timestamptz, -- set when a request moves to cancelled
	notes          text,
	chosen_file_id bigint REFERENCES file(id), -- the G-code actually used; closes the loop with search ("which G-code worked for model X?")
	created_at     timestamptz NOT NULL DEFAULT now(),
	updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Postgres does not index FK columns automatically (the 0002 note):
-- the model detail page (issue 016) shows a model's open requests, so
-- model_id gets an index. person_id and chosen_file_id have no query
-- path in v1 and stay unindexed.
CREATE INDEX print_request_model_idx ON print_request (model_id);