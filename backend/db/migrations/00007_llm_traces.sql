-- +goose Up
CREATE TABLE llm_traces (
    id            uuid PRIMARY KEY,
    trace_id      text NOT NULL,
    name          text NOT NULL,
    model         text NOT NULL DEFAULT '',
    kind          text NOT NULL,
    input_tokens  integer NOT NULL DEFAULT 0,
    output_tokens integer NOT NULL DEFAULT 0,
    cost_usd      double precision NOT NULL DEFAULT 0,
    latency_ms    bigint NOT NULL DEFAULT 0,
    input         text NOT NULL DEFAULT '',
    output        text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX llm_traces_trace_idx ON llm_traces (trace_id, created_at);

-- +goose Down
DROP TABLE llm_traces;
