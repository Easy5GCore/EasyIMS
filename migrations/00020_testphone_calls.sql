-- +goose Up
-- Test phone calls to phones (ADR-0037 amendment): a test line calls a real
-- phone from the Test phone page, and the call is kept in the same history
-- as the scheduled runs. kind is self_test (lines A and B call each other)
-- or call; the Status, Health and metrics of the test phone read self_test
-- rows only, so an unanswered call to a phone never turns the probe red.
-- target is who the call went to, as the user gave it; call_info holds the
-- call's summary (JSON: progress, codec, who answered, audio both ways).
-- Every existing row is a self-test.
ALTER TABLE testphone_runs
  ADD COLUMN kind      VARCHAR(16)  NOT NULL DEFAULT 'self_test' AFTER trigger_by,
  ADD COLUMN target    VARCHAR(255) NOT NULL DEFAULT '' AFTER kind,
  ADD COLUMN call_info MEDIUMTEXT   NULL,
  ADD KEY testphone_runs_kind (kind, started_at);

-- +goose Down
ALTER TABLE testphone_runs
  DROP KEY testphone_runs_kind,
  DROP COLUMN call_info,
  DROP COLUMN target,
  DROP COLUMN kind;
