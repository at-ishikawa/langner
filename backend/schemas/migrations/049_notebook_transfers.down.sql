-- Reverse 049_notebook_transfers.
DROP TABLE IF EXISTS notebook_transfers;
ALTER TABLE users DROP COLUMN IF EXISTS is_admin;
