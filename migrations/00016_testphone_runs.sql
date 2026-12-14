-- +goose Up
-- The built-in test phone (ADR-0037): one row per run of the synthetic
-- subscriber probe. steps holds each step's name, status, timing and detail
-- (JSON); trace holds the SIP messages the two test lines sent and received
-- (JSON, digest responses masked). No subscriber key is ever stored here.
-- Kept for the retention set on the Test phone page (app_settings
-- testphone.settings).
CREATE TABLE testphone_runs (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  started_at  DATETIME(3)  NOT NULL,
  finished_at DATETIME(3)  NOT NULL,
  trigger_by  VARCHAR(64)  NOT NULL DEFAULT 'schedule',
  ok          TINYINT(1)   NOT NULL,
  failed_step VARCHAR(32)  NOT NULL DEFAULT '',
  error       VARCHAR(1024) NOT NULL DEFAULT '',
  duration_ms INT UNSIGNED NOT NULL DEFAULT 0,
  steps       MEDIUMTEXT   NOT NULL,
  trace       MEDIUMTEXT   NOT NULL,
  KEY testphone_runs_started (started_at),
  KEY testphone_runs_ok (ok, started_at)
);

-- +goose Down
DROP TABLE testphone_runs;
