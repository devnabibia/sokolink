# SokoLink

Agricultural logistics that treats spoilage as the objective: every lot has a shelf-life clock, and the platform matches produce, buyers, vehicles and cold storage before it runs out.

## Run it

```sh
docker compose up --build
```

Dashboard: http://localhost:3000 · API: http://localhost:8080 · NATS monitor: http://localhost:8222

The database seeds sample produce, demand, vehicles and warehouses around western Kenya. On first start, PostgreSQL runs the numbered SQL files in db/, including the user-account migration.

For local development without Docker for the app services: start postgres, redis and nats from compose, then run go run . in services/api, cargo run in services/matcher, and npm install && npm run dev in web.

## Accounts and API authentication

The dashboard supports farmer, buyer and transporter registration. Passwords are hashed with bcrypt. Successful registration/login returns a signed bearer token that expires after 24 hours; the web app keeps it in session storage and sends it on API requests.

Public endpoints:
- POST /api/auth/register — name, phone, optional email, password (minimum 10 characters), and role (farmer, buyer or transporter).
- POST /api/auth/login — identifier (phone or email) and password.
- GET /healthz and GET /readyz.

All /api/* marketplace endpoints require Authorization: Bearer <token>. Write actions are role-gated. Admin accounts cannot self-register; configure ADMIN_EMAIL, ADMIN_PHONE, and ADMIN_PASSWORD (at least 12 characters) to bootstrap the first admin on API startup. Set AUTH_SECRET to a random secret of at least 32 characters in production. Set USSD_CALLBACK_TOKEN to a separate random secret of at least 32 characters; the USSD gateway must send it as X-USSD-Token (or the token form field). Never use the local development signing key in a deployed environment.

For an existing database, apply migrations in order: db/003_users.sql, db/004_profile_ownership.sql, db/005_daraja_payments.sql, then db/006_settlement_audit.sql and db/007_b2c_disbursements.sql before deploying this API version. The profile-ownership migration adds explicit user links to farmer, buyer and transporter profiles. Existing profiles remain unclaimed; they are never silently assigned to a new account based only on a matching phone number. SQL files in db/ are automatically applied only when a new Docker Postgres data volume is initialized; they are not an automatic migration system for an existing hosted database.

## M-Pesa Daraja sandbox setup

Set these server-side environment variables on the API service (never in the React app):
- `PAYMENTS_PROVIDER=daraja`
- `MPESA_ENV=sandbox`
- `MPESA_CONSUMER_KEY` and `MPESA_CONSUMER_SECRET` from your Daraja sandbox app
- `MPESA_SHORTCODE=174379` and `MPESA_PASSKEY` from the Lipa na M-Pesa sandbox credentials
- `MPESA_CALLBACK_TOKEN`: a separate random secret of at least 32 characters
- `MPESA_CALLBACK_URL`: public HTTPS URL ending in `/api/payments/mpesa/callback`

The callback URL must be reachable by Safaricom. The callback token is appended as a query parameter by the API. STK request acceptance is not payment confirmation: only a matching successful callback with the expected checkout ID, amount and buyer phone changes escrow to held. Callback processing is idempotent.

The initial integration collects into the configured SokoLink shortcode. A marketplace serving independent merchants may require each merchant's own Daraja credentials or an approved aggregator arrangement; do not collect on behalf of third parties without Safaricom's approval. B2C payout and refund disbursement requests are implemented behind an admin action and remain pending until Safaricom's asynchronous result callback confirms success. B2C reversals are not supported by Safaricom's API; refunds are separate B2C payments. Use sandbox credentials only for testing.

## M-Pesa B2C disbursements

Configure these server-side variables on the API service; never put them in the dashboard:
- `MPESA_B2C_INITIATOR_NAME`: the Daraja API initiator username with the ORG B2C API initiator role.
- `MPESA_B2C_SECURITY_CREDENTIAL`: the base64 RSA-encrypted initiator password generated with the matching Safaricom environment certificate (PKCS #1.5).
- `MPESA_B2C_SHORTCODE`: explicit approved B2C or one-account shortcode (there is no fallback to the STK shortcode).
- `MPESA_B2C_RESULT_URL`: public HTTPS URL ending in `/api/payments/mpesa/b2c/result`.
- `MPESA_B2C_TIMEOUT_URL`: public HTTPS URL ending in `/api/payments/mpesa/b2c/timeout`.
- `MPESA_B2C_CALLBACK_TOKEN`: a separate random secret of at least 32 characters.
- `MPESA_B2C_STATUS_RESULT_URL`: public HTTPS URL ending in `/api/payments/mpesa/b2c/status/result`.
- `MPESA_B2C_STATUS_TIMEOUT_URL`: public HTTPS URL ending in `/api/payments/mpesa/b2c/status/timeout`.

The admin-only Settlements tab can submit a pending farmer payout or buyer refund. Each request is recorded before calling Safaricom with a unique originator conversation ID. An accepted acknowledgement is not payment confirmation. Only a successful result callback with matching amount, recipient and receipt changes escrow to `released` or `refunded` and writes the settlement audit. Failed attempts can be retried; network-ambiguous and timed-out requests are deliberately blocked from automatic retry until reconciled. B2C refunds are new payments to the buyer, not transaction reversals. Do not enable real-money disbursements until Safaricom has approved the B2C product, shortcode, initiator and credentials.

The admin Settlements panel can query Safaricom's Transaction Status API for accepted, timed-out or network-ambiguous B2C requests using the original originator conversation ID. Query callbacks are recorded as evidence only: they do not automatically release escrow or unlock a retry. An administrator must reconcile the returned result and actual M-Pesa receipt before using the manual confirmation workflow. Configure the two status callback URLs above and apply `db/007_b2c_disbursements.sql`, `db/008_b2c_status_queries.sql` and `db/009_b2c_status_evidence.sql`. B2C uses the same Daraja OAuth consumer key/secret as STK but separate initiator credentials.

## Settlement reconciliation

Collected funds are never marked as paid out merely because a delivery was confirmed. In the current Daraja workflow, completed deliveries enter `payout_pending` and cancelled paid orders enter `refund_pending`.

Administrators can use the authenticated settlement endpoints:
- `GET /api/settlements` — list pending settlements (admin only). Payouts are directed to the farmer linked to the produce lot; refunds return to the buyer.
- `POST /api/settlements/{match_id}/confirm` — record the actual M-Pesa transaction reference after the transfer/refund has been completed manually. Example body: `{"reference":"QWERTY12345"}`.

The API validates the reference, returns 404 for unknown matches, locks the escrow row, prevents duplicate M-Pesa references, records the recipient and administrator in `settlement_audit`, and only then changes escrow to `released` or `refunded`. The admin-only Settlements tab in the dashboard provides this queue and confirmation form. This is an audit/reconciliation workflow, **not an automated B2C transfer**. Do not confirm a settlement until the actual transfer is visible in M-Pesa. Apply `db/006_settlement_audit.sql` to existing databases before deploying this change.

## Layout

| Path | Role |
|---|---|
| services/api (Go) | REST + USSD, authentication, lots, orders, match lifecycle, escrow, cold storage, outbox relay, Redis geo-index and idempotency |
| services/matcher (Rust) | Rolling-batch matching, vehicle dispatch, spoilage-risk scoring and stale-proposal expiry |
| web (React + TypeScript) | Sign-in, registration, dispatch board, produce/demand forms, fleet and storage |
| db | Postgres schema, seed data and numbered SQL migrations |

## How the pieces talk

- Postgres is the source of truth. State changes write events to the outbox in the same transaction.
- The Go relay publishes outbox rows to NATS JetStream. A durable consumer appends them to events for the dashboard activity feed.
- The Rust matcher runs a transaction per batch: spoil expired lots, score risk, expire stale proposals, match and dispatch. FOR UPDATE SKIP LOCKED avoids conflicts with the API.
- Redis holds the transporter geo-index, stats cache, idempotency replays and USSD retry markers.

Lifecycle: proposed → accepted (escrow held) → picked_up → delivered (escrow released). Declining or letting a proposal go stale returns quantities to the pool and frees the vehicle.

## API

| Method | Path | Purpose |
|---|---|---|
| GET | /api/lots, /api/orders, /api/matches, /api/payments, /api/transporters, /api/warehouses, /api/events, /api/stats, /api/crops | Authenticated reads; payment history is buyer/admin scoped |
| POST | /api/lots | Farmer lists produce |
| POST | /api/orders | Buyer posts demand |
| POST | /api/lots/{id}/store | Reserve nearest cold room |
| POST | /api/matches/{id}/accept, pickup, deliver, decline | Match lifecycle |
| POST | /api/settlements/{match_id}/dispatch | Admin submits a B2C payout or refund request |
| POST | /api/payments/mpesa/b2c/result, /api/payments/mpesa/b2c/timeout | Safaricom B2C callbacks |
| POST | /api/transporters, /api/transporters/{id}/location | Transporter profile and GPS ping |
| POST | /ussd | Africa's Talking-style callback |

## Production blockers

- Farmer, buyer and transporter profiles are linked to authenticated user IDs when first created. Profile creation cannot take over an existing unclaimed phone record. Cold-storage requests, transporter GPS updates and match accept/pickup/delivery/decline actions are checked against the linked profile. Marketplace listings and aggregate statistics remain shared across participants by design; transporter phone numbers are masked in the shared fleet list.
- Daraja sandbox STK Push collection is implemented. The buyer receives a payment prompt when an assigned transporter accepts a match; pickup is blocked until the callback confirms the exact amount and phone. A successful callback marks escrow as held. Production collections require approved merchant credentials and a permitted shortcode. B2C disbursements are implemented as an admin-triggered, asynchronous workflow. A successful callback is required before escrow becomes released/refunded. Safaricom does not support B2C reversal through this API; refunds are new B2C payments. Reconcile timed-out or network-ambiguous requests before any retry.
- USSD callbacks require the configured shared callback token and are scoped to an active farmer account.
- Login and registration are rate-limited by client IP. Password reset, phone/email verification and session revocation remain outstanding.
- Quality disputes need photo evidence and a grading workflow on delivery.
- Matching uses straight-line distance and a fixed speed; use road routing and weather-aware risk for operational accuracy.
- Dashboard polls every 4 s; move to SSE or WebSockets when needed.
- Idempotency has a small first-use race; use a Redis SETNX lock for strict guarantees.