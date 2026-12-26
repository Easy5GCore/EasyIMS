-- +goose Up
-- The owner's own addresses (PUT /owner management, transit and address):
-- optional IPs EasyManager sends to every product it owns.
ALTER TABLE owner ADD COLUMN management VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE owner ADD COLUMN transit VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE owner ADD COLUMN address VARCHAR(64) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE owner DROP COLUMN address;
ALTER TABLE owner DROP COLUMN transit;
ALTER TABLE owner DROP COLUMN management;
