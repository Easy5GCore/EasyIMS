-- +goose Up
-- The IMEI's TAC (first 8 digits) of the last device seen behind an identity,
-- read from the REGISTER's +sip.instance (htable ue_imei on the P-CSCF). Empty
-- when the phone sent none. Reported to a linked EasyOpen5GS with the device
-- name so the core can name every SIM in the same phone model.
ALTER TABLE ue_devices ADD COLUMN tac VARCHAR(8) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ue_devices DROP COLUMN tac;
