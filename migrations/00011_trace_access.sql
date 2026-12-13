-- +goose Up
-- The access of a traced dialog's two sides, for the SIP trace's access
-- filter (VoLTE, VoNR, VoWiFi): access_mo is the originating side's
-- (caller, SMS sender, registering or subscribing UE), access_mt the
-- terminating side's, each a comma-separated set of lte, nr and wifi read
-- from P-Access-Network-Info (internal/tracing/access.go). Empty: no UE in
-- the dialog said. NULL: not recorded yet; easyims-api fills in the
-- dialogs stored before this column existed when it starts.
ALTER TABLE trace_dialogs
    ADD COLUMN access_mo VARCHAR(16) NULL AFTER failed,
    ADD COLUMN access_mt VARCHAR(16) NULL AFTER access_mo;

-- +goose Down
ALTER TABLE trace_dialogs DROP COLUMN access_mt, DROP COLUMN access_mo;
