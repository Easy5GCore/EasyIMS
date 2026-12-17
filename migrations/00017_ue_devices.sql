-- +goose Up
-- The last device seen behind each subscriber identity (internal/devices):
-- the User-Agent of its REGISTER as the P-CSCF recorded it (htable ue_dev),
-- kept so the GUI can still name the phone when it is not registered. The
-- identity is the IMPU's user part (an IMSI or an MSISDN without "+"). No
-- secret is stored; the User-Agent is what the phone sent.
CREATE TABLE ue_devices (
  identity   VARCHAR(64)  NOT NULL PRIMARY KEY,
  user_agent VARCHAR(512) NOT NULL,
  impu       VARCHAR(255) NOT NULL DEFAULT '',
  first_seen DATETIME(3)  NOT NULL,
  last_seen  DATETIME(3)  NOT NULL
);

-- +goose Down
DROP TABLE ue_devices;
