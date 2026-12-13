-- +goose Up
-- Charging records (ADR-0031, amendment "Charging records"): one row per
-- call leg or SMS the IMS charged or tried to charge, merged from the
-- lines its producers wrote (the S-CSCF, the SMSC, easyims-chfgw). rkey
-- is the sha256 of the Ro Session-Id, or of the Call-ID and direction when
-- no CCR was sent; src_lines holds each source's line as received (JSON
-- object by source), from which the other columns are derived again on
-- every new line, so a line stored twice changes nothing. Times are UTC.
-- Kept for the retention set on the Charging page (app_settings
-- charging.records).
CREATE TABLE charging_records (
  id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  rkey         CHAR(64) CHARACTER SET ascii NOT NULL,
  kind         VARCHAR(8)      NOT NULL,
  mode         VARCHAR(8)      NOT NULL DEFAULT '',
  direction    VARCHAR(8)      NOT NULL DEFAULT '',
  subscriber   VARCHAR(255)    NOT NULL DEFAULT '',
  other_party  VARCHAR(255)    NOT NULL DEFAULT '',
  started_at   DATETIME(3)     NOT NULL,
  answered_at  DATETIME(3)     NULL,
  ended_at     DATETIME(3)     NULL,
  duration_s   INT UNSIGNED    NULL,
  requested    BIGINT UNSIGNED NOT NULL DEFAULT 0,
  granted      BIGINT UNSIGNED NOT NULL DEFAULT 0,
  used         BIGINT UNSIGNED NOT NULL DEFAULT 0,
  result       VARCHAR(24)     NOT NULL,
  policy       VARCHAR(24)     NOT NULL DEFAULT '',
  rc_initial   INT             NOT NULL DEFAULT 0,
  rc_update    INT             NOT NULL DEFAULT 0,
  rc_final     INT             NOT NULL DEFAULT 0,
  ccr_count    INT UNSIGNED    NOT NULL DEFAULT 0,
  ro_peer      VARCHAR(255)    NOT NULL DEFAULT '',
  chf_root     VARCHAR(512)    NOT NULL DEFAULT '',
  chf_resource VARCHAR(255)    NOT NULL DEFAULT '',
  reason       VARCHAR(512)    NOT NULL DEFAULT '',
  session_id   VARCHAR(512)    NOT NULL DEFAULT '',
  call_id      VARCHAR(512)    NOT NULL DEFAULT '',
  sources      VARCHAR(32)     NOT NULL DEFAULT '',
  src_lines    MEDIUMTEXT      NOT NULL,
  received_at  DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY charging_records_rkey (rkey),
  KEY charging_records_started (started_at, id),
  KEY charging_records_subscriber (subscriber, started_at),
  KEY charging_records_result (result, started_at),
  KEY charging_records_mode (mode, started_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE charging_records;
