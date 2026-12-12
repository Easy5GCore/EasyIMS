-- +goose Up
-- Supplementary-service data of the MMTel TAS, in its own database
-- ("mmtel", user "mmtel") so the UE-facing Ut server reaches nothing else.
-- services holds one simservs document (TS 24.623) per subscriber: the
-- XML is authoritative; the phone changes it over Ut, the GUI through
-- easyims-api, and the TAS reads it per call. msisdn mirrors the HSS so a
-- number in P-Served-User or an XCAP URI finds the row. ut_ha1 is the
-- HTTP Digest HA1 values for Ut, a JSON object of username to HA1
-- (password-equivalent; never shown or logged).
CREATE TABLE services (
  imsi CHAR(15) NOT NULL PRIMARY KEY,
  msisdn VARCHAR(20) NOT NULL DEFAULT '',
  doc MEDIUMTEXT NOT NULL,
  etag CHAR(16) NOT NULL,
  version INT UNSIGNED NOT NULL DEFAULT 1,
  dnd TINYINT(1) NOT NULL DEFAULT 0,
  ut_ha1 TEXT NULL,
  ut_realm VARCHAR(255) NULL,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_by VARCHAR(64) NOT NULL DEFAULT '',
  last_ut_at DATETIME(6) NULL,
  last_ut_ip VARCHAR(45) NULL,
  last_ut_agent VARCHAR(255) NULL,
  KEY services_msisdn (msisdn)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Every version of a document, newest last: who changed it (ut, gui,
-- api, provision) and a one-line summary. Pruned to 50 per subscriber.
CREATE TABLE services_history (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  imsi CHAR(15) NOT NULL,
  version INT UNSIGNED NOT NULL,
  doc MEDIUMTEXT NOT NULL,
  dnd TINYINT(1) NOT NULL DEFAULT 0,
  source VARCHAR(16) NOT NULL,
  actor VARCHAR(64) NOT NULL DEFAULT '',
  summary VARCHAR(512) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  KEY services_history_imsi (imsi, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Address bindings for Ut without a challenge (IR.92 §2.2.2): the UE
-- addresses each public identity registered from, learnt from the
-- third-party REGISTERs the S-CSCF sends the TAS. Expired rows are
-- ignored and swept.
CREATE TABLE ut_bindings (
  addr VARCHAR(45) NOT NULL,
  impu VARCHAR(255) NOT NULL,
  imsi CHAR(15) NOT NULL DEFAULT '',
  expires_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (addr, impu),
  KEY ut_bindings_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE ut_bindings;
DROP TABLE services_history;
DROP TABLE services;
