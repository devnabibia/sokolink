-- Account credentials are separate from marketplace profiles so a user can
-- authenticate before creating a farmer, buyer or transporter profile.
CREATE TABLE users (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name          text NOT NULL,
  phone         text NOT NULL UNIQUE,
  email         text UNIQUE,
  password_hash text NOT NULL,
  role          text NOT NULL CHECK (role IN ('farmer','buyer','transporter','admin')),
  active        boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX users_role_active ON users(role) WHERE active;
