-- Link each marketplace profile to exactly one authenticated account.
-- Existing profiles remain unclaimed (NULL) and must not be auto-assigned by phone.
ALTER TABLE farmers
  ADD COLUMN user_id uuid REFERENCES users(id) ON DELETE RESTRICT;
ALTER TABLE buyers
  ADD COLUMN user_id uuid REFERENCES users(id) ON DELETE RESTRICT;
ALTER TABLE transporters
  ADD COLUMN user_id uuid REFERENCES users(id) ON DELETE RESTRICT;

CREATE UNIQUE INDEX farmers_user_id_unique ON farmers(user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX buyers_user_id_unique ON buyers(user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX transporters_user_id_unique ON transporters(user_id) WHERE user_id IS NOT NULL;
