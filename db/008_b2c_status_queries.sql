-- Store transaction-status queries separately from the original B2C request.
-- Query callbacks are evidence for manual reconciliation, never direct settlement.
ALTER TABLE b2c_disbursements
  ADD COLUMN status_query_originator_id text,
  ADD COLUMN status_query_conversation_id text,
  ADD COLUMN status_query_status text,
  ADD COLUMN status_query_description text,
  ADD COLUMN status_query_payload jsonb;
CREATE UNIQUE INDEX b2c_status_query_originator_unique
  ON b2c_disbursements(status_query_originator_id)
  WHERE status_query_originator_id IS NOT NULL;
