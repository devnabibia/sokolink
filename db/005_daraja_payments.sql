-- Daraja STK collection ledger. Never treat an STK acknowledgement as a paid transaction.
ALTER TABLE escrow DROP CONSTRAINT IF EXISTS escrow_status_check;
ALTER TABLE escrow ADD CONSTRAINT escrow_status_check
  CHECK (status IN ('pending','held','failed','payout_pending','released','refund_pending','refunded','cancelled'));

CREATE TABLE payment_transactions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  match_id uuid NOT NULL REFERENCES matches(id),
  provider text NOT NULL CHECK (provider IN ('daraja')),
  merchant_request_id text NOT NULL,
  checkout_request_id text NOT NULL UNIQUE,
  phone text NOT NULL,
  amount_kes bigint NOT NULL CHECK (amount_kes > 0),
  status text NOT NULL CHECK (status IN ('pending','success','failed')),
  mpesa_receipt text UNIQUE,
  result_code integer,
  result_description text,
  callback_payload jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX payment_transactions_match ON payment_transactions(match_id, created_at DESC);
