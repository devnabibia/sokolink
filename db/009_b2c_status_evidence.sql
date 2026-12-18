ALTER TABLE b2c_disbursements
  ADD COLUMN status_query_transaction_status text,
  ADD COLUMN status_query_receipt text,
  ADD COLUMN status_query_amount_kes bigint;
