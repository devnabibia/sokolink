-- Durable B2C disbursement attempts. A request acknowledgement is not settlement.
CREATE TABLE b2c_disbursements (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  match_id uuid NOT NULL REFERENCES matches(id),
  kind text NOT NULL CHECK (kind IN ('payout','refund')),
  originator_conversation_id text NOT NULL UNIQUE,
  conversation_id text,
  transaction_id text UNIQUE,
  amount_kes bigint NOT NULL CHECK (amount_kes >= 10 AND amount_kes <= 250000),
  recipient_phone text NOT NULL,
  status text NOT NULL CHECK (status IN ('submitting','accepted','submission_unknown','rejected','success','failed','timed_out')),
  result_code integer,
  result_description text,
  callback_payload jsonb,
  initiated_by uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  completed_at timestamptz
);
CREATE INDEX b2c_disbursements_match ON b2c_disbursements(match_id, created_at DESC);
CREATE UNIQUE INDEX b2c_one_active_attempt_per_match_kind
  ON b2c_disbursements(match_id, kind)
  WHERE status IN ('submitting','accepted','submission_unknown','timed_out');
