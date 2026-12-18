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

For an existing database, apply db/003_users.sql and then db/004_profile_ownership.sql before deploying this API version. The profile-ownership migration adds explicit user links to farmer, buyer and transporter profiles. Existing profiles remain unclaimed; they are never silently assigned to a new account based only on a matching phone number. SQL files in db/ are automatically applied only when a new Docker Postgres data volume is initialized; they are not an automatic migration system for an existing hosted database.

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
| GET | /api/lots, /api/orders, /api/matches, /api/transporters, /api/warehouses, /api/events, /api/stats, /api/crops | Authenticated reads |
| POST | /api/lots | Farmer lists produce |
| POST | /api/orders | Buyer posts demand |
| POST | /api/lots/{id}/store | Reserve nearest cold room |
| POST | /api/matches/{id}/accept, pickup, deliver, decline | Match lifecycle |
| POST | /api/transporters, /api/transporters/{id}/location | Transporter profile and GPS ping |
| POST | /ussd | Africa's Talking-style callback |

## Production blockers

- Farmer, buyer and transporter profiles are linked to authenticated user IDs when first created. Profile creation cannot take over an existing unclaimed phone record. Cold-storage requests, transporter GPS updates and match accept/pickup/delivery/decline actions are checked against the linked profile. Marketplace listings and aggregate statistics remain shared across participants by design; transporter phone numbers are masked in the shared fleet list.
- mockPayments only logs. Implement M-Pesa Daraja STK Push, B2C payouts, verified callbacks, reconciliation and reversals before accepting real money.
- USSD callbacks require the configured shared callback token and are scoped to an active farmer account.
- Login and registration are rate-limited by client IP. Password reset, phone/email verification and session revocation remain outstanding.
- Quality disputes need photo evidence and a grading workflow on delivery.
- Matching uses straight-line distance and a fixed speed; use road routing and weather-aware risk for operational accuracy.
- Dashboard polls every 4 s; move to SSE or WebSockets when needed.
- Idempotency has a small first-use race; use a Redis SETNX lock for strict guarantees.