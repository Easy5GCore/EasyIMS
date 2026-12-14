-- +goose Up
-- MMS sender identities (ADR-0030 decision 3), in their own database
-- ("mms", user "mms") so the UE-facing MM1 front reaches nothing else.
-- phones holds one row per subscriber with an MSISDN, mirrored from the
-- HSS by easyims-api: the MM1 front accepts messages only to and from
-- these numbers. token_hash is the SHA-256 of the subscriber's MMSC URL
-- token (the token itself is shown once and never stored); static_ip is
-- the subscriber's fixed UE address for the static-IP identity mode.
CREATE TABLE phones (
  msisdn VARCHAR(20) NOT NULL PRIMARY KEY,
  imsi VARCHAR(15) NOT NULL DEFAULT '',
  token_hash CHAR(64) NULL,
  token_hint VARCHAR(8) NULL,
  token_set_at DATETIME(6) NULL,
  token_set_by VARCHAR(64) NULL,
  static_ip VARCHAR(45) NULL,
  last_seen_at DATETIME(6) NULL,
  last_seen_ip VARCHAR(45) NULL,
  last_seen_agent VARCHAR(255) NULL,
  sent INT UNSIGNED NOT NULL DEFAULT 0,
  refused INT UNSIGNED NOT NULL DEFAULT 0,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  UNIQUE KEY phones_token (token_hash),
  UNIQUE KEY phones_static_ip (static_ip)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE phones;
