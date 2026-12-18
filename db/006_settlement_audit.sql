-- Auditable manual settlement confirmation for collected escrow.
-- A payout/refund is only marked complete after an administrator records the
-- actual M-Pesa transaction reference. This does not initiate a Daraja transfer.
CREATE TABLE settlement_audit (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  match_id uuid NOT NULL REFERENCES matches(id),
  kind text NOT NULL CHECK (kind IN ('payout','refund')),
  amount_kes bigint NOT NULL CHECK (amount_kes > 0),
  recipient_phone text NOT NULL,
  provider_reference text NOT NULL UNIQUE,
  settled_by uuid NOT NULL REFERENCES users(id),
  settled_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX settlement_audit_match ON settlement_audit(match_id, settled_at DESC);
