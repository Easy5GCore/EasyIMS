-- +goose Up
-- Call records (ADR-0036): one row per call, built by the correlator from
-- the S-CSCF's accounting (acc and missed_calls), the PSTN gateway's CDR
-- and, when retained, the SIP trace. call_id is the SIP Call-ID of the
-- IMS leg (unique); src_lines holds the source rows as received (JSON
-- object by source), from which every other column is derived again on
-- each new row, so a row seen twice changes nothing. Times are UTC.
-- Kept for the retention set on the Call records page (app_settings
-- calls.records, default 365 days).
CREATE TABLE call_records (
  id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  call_id      VARCHAR(255) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  started_at   DATETIME(3)     NOT NULL,
  answered_at  DATETIME(3)     NULL,
  ended_at     DATETIME(3)     NULL,
  setup_ms     INT UNSIGNED    NULL,
  duration_s   INT UNSIGNED    NULL,
  from_number  VARCHAR(128)    NOT NULL DEFAULT '',
  to_number    VARCHAR(128)    NOT NULL DEFAULT '',
  direction    VARCHAR(12)     NOT NULL DEFAULT 'onnet',
  access_from  VARCHAR(16)     NOT NULL DEFAULT '',
  access_to    VARCHAR(16)     NOT NULL DEFAULT '',
  result       VARCHAR(16)     NOT NULL,
  sip_code     INT             NOT NULL DEFAULT 0,
  sip_reason   VARCHAR(128)    NOT NULL DEFAULT '',
  forwarded_to VARCHAR(128)    NOT NULL DEFAULT '',
  voicemail    BOOLEAN         NOT NULL DEFAULT FALSE,
  video        BOOLEAN         NOT NULL DEFAULT FALSE,
  carrier      VARCHAR(64)     NOT NULL DEFAULT '',
  synthetic    BOOLEAN         NOT NULL DEFAULT FALSE,
  state        VARCHAR(8)      NOT NULL DEFAULT 'open',
  src_lines    MEDIUMTEXT      NOT NULL,
  updated_at   DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY call_records_call_id (call_id),
  KEY call_records_started (started_at, id),
  KEY call_records_from (from_number, started_at),
  KEY call_records_to (to_number, started_at),
  KEY call_records_result (result, started_at),
  KEY call_records_direction (direction, started_at),
  KEY call_records_state (state, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- The PSTN gateway's CDR lines (Asterisk's internal CDR file): the
-- carrier of each PSTN call. Outgoing lines carry the IMS leg's Call-ID
-- (ims_callid); incoming ones are matched by time and numbers.
CREATE TABLE call_gateway_cdr (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  uniqueid    VARCHAR(64) CHARACTER SET ascii NOT NULL,
  started_at  DATETIME(3)     NOT NULL,
  answered_at DATETIME(3)     NULL,
  ended_at    DATETIME(3)     NULL,
  billsec     INT UNSIGNED    NOT NULL DEFAULT 0,
  disposition VARCHAR(16)     NOT NULL DEFAULT '',
  src         VARCHAR(128)    NOT NULL DEFAULT '',
  dst         VARCHAR(128)    NOT NULL DEFAULT '',
  carrier     VARCHAR(64)     NOT NULL DEFAULT '',
  ims_callid  VARCHAR(255) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  UNIQUE KEY call_gateway_cdr_uid (uniqueid),
  KEY call_gateway_cdr_started (started_at),
  KEY call_gateway_cdr_callid (ims_callid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE call_gateway_cdr;
DROP TABLE call_records;
