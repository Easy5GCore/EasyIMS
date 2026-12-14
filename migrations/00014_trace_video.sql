-- +goose Up
-- Whether a traced call carried video (ADR-0038), for the SIP trace's call
-- list: a bit mask of the SDP seen in the dialog (1 a request offered a
-- video stream, 2 a response accepted one; a stream with port 0 is
-- refused and counts for neither). A call carried video when both are set.
ALTER TABLE trace_dialogs
    ADD COLUMN video TINYINT UNSIGNED NOT NULL DEFAULT 0 AFTER access_mt;

-- +goose Down
ALTER TABLE trace_dialogs DROP COLUMN video;
