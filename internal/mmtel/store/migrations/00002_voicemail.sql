-- +goose Up
-- Voicemail (ADR-0033). One mailbox per subscriber, keyed by IMSI and
-- numbered by the MSISDN (Asterisk's mailbox and the number its default
-- greeting reads out). on_* choose which unanswered calls go to voicemail;
-- an explicit forward the subscriber set wins. pin_hash is an argon2id
-- hash (never shown or logged); pin_failures and locked_until slow down
-- guessing. The counts are what Asterisk last reported (externnotify) or
-- what the GUI and the retention sweep left; sms_new is the count the last
-- SMS indication carried (NULL: none sent yet).
CREATE TABLE voicemail_boxes (
  imsi CHAR(15) NOT NULL PRIMARY KEY,
  msisdn VARCHAR(20) NOT NULL DEFAULT '',
  enabled TINYINT(1) NOT NULL DEFAULT 0,
  on_busy TINYINT(1) NOT NULL DEFAULT 1,
  on_no_answer TINYINT(1) NOT NULL DEFAULT 1,
  on_unreachable TINYINT(1) NOT NULL DEFAULT 1,
  pin_hash VARCHAR(255) NULL,
  pin_set_at DATETIME(6) NULL,
  pin_failures INT NOT NULL DEFAULT 0,
  locked_until DATETIME(6) NULL,
  new_msgs INT NOT NULL DEFAULT 0,
  old_msgs INT NOT NULL DEFAULT 0,
  urgent_msgs INT NOT NULL DEFAULT 0,
  counts_at DATETIME(6) NULL,
  sms_new INT NULL,
  sms_at DATETIME(6) NULL,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_by VARCHAR(64) NOT NULL DEFAULT '',
  KEY voicemail_boxes_msisdn (msisdn)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- message-summary subscriptions (TS 24.606, RFC 3842) easyims-mmtel
-- holds: the dialog it NOTIFYs in, kept here so a restart keeps it.
CREATE TABLE mwi_subscriptions (
  id VARCHAR(191) NOT NULL PRIMARY KEY,
  imsi CHAR(15) NOT NULL,
  call_id VARCHAR(255) NOT NULL,
  local_tag VARCHAR(64) NOT NULL,
  remote_tag VARCHAR(128) NOT NULL,
  local_uri VARCHAR(512) NOT NULL,
  remote_uri VARCHAR(512) NOT NULL,
  target VARCHAR(512) NOT NULL,
  routes TEXT NOT NULL,
  cseq INT NOT NULL DEFAULT 0,
  user_agent VARCHAR(255) NOT NULL DEFAULT '',
  expires_at DATETIME(6) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  KEY mwi_subscriptions_imsi (imsi),
  KEY mwi_subscriptions_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE mwi_subscriptions;
DROP TABLE voicemail_boxes;
