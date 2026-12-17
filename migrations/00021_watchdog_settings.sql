-- +goose Up
-- Self-recovery (watchdog) switches (ADR-0043 amendment): the database is the
-- source of truth, so a backup and restore brings them back. The API pushes
-- them to the agent, which keeps its own copy only as the last known values
-- for when the API is down. One row (id is always 1). off_units is a JSON
-- array of systemd unit names that automatic recovery is turned off for.
CREATE TABLE watchdog_settings (
  id         TINYINT UNSIGNED NOT NULL PRIMARY KEY,
  enabled    BOOLEAN          NOT NULL DEFAULT TRUE,
  off_units  TEXT             NOT NULL,
  updated_by VARCHAR(64)      NOT NULL DEFAULT '',
  updated_at DATETIME(3)      NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  CONSTRAINT watchdog_settings_single CHECK (id = 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE watchdog_settings;
