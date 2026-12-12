-- +goose Up
-- History of the structured settings that aren't configuration files: the
-- network model, trace retention, the log shipping destinations, the
-- sign-in policy and the packet-core profile. One row per saved (or, for
-- the network, confirmed) value and per rollback; value is the setting's
-- JSON. These settings hold no secrets (keys and passwords live in the
-- secret store). The deployed IMS site has its own history, site_versions.
CREATE TABLE settings_versions (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  kind        VARCHAR(32)     NOT NULL,
  created_at  DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  source      VARCHAR(16)     NOT NULL,
  actor_id    BIGINT UNSIGNED NULL,
  actor_name  VARCHAR(128)    NOT NULL DEFAULT '',
  summary     VARCHAR(512)    NOT NULL DEFAULT '',
  value       LONGTEXT        NOT NULL,
  sha256      CHAR(64)        NOT NULL,
  KEY settings_versions_kind (kind, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- A configuration file a change removed is recorded as a revision too, so
-- the history shows the removal and a rollback re-creates the file
-- knowingly.
ALTER TABLE config_revisions ADD COLUMN deleted BOOLEAN NOT NULL DEFAULT FALSE AFTER raw_sha256;

-- +goose Down
ALTER TABLE config_revisions DROP COLUMN deleted;
DROP TABLE settings_versions;
