# SokoLink

Agricultural logistics that treats spoilage as the objective: every lot has a shelf-life clock, and the platform matches produce, buyers, vehicles and cold storage before it runs out.

## Run it

```
docker compose up --build
```

Dashboard: http://localhost:3000 · API: http://localhost:8080 · NATS monitor: http://localhost:8222

The database seeds with 4 lots, 4 orders, 4 vehicles, 3 warehouses and 3 buyers around western Kenya, so the matcher has work on first start. Give it up to 20 seconds, then open the Board.

For local development without Docker for the app services: start `postgres redis nats` from the compose file, then `go run .` in `services/api`, `cargo run` in `services/matcher`, and `npm install && npm run dev` in `web`.

## Layout

| Path | Role |
|---|---|
| `services/api` (Go) | REST + USSD channels, lots, orders, match lifecycle, escrow, cold storage, outbox relay to NATS, Redis geo-index and idempotency |
| `services/matcher` (Rust) | Rolling-batch matching, vehicle dispatch, spoilage-risk scoring, stale-proposal expiry. Pure logic in `engine.rs` with unit tests |
| `web` (React + TypeScript) | Dispatch board, forms for produce and demand, fleet and storage |
| `db` | Postgres schema and seed data |

## How the pieces talk

- Postgres is the source of truth. Every state change writes an event to the `outbox` table in the same transaction.
- The Go relay publishes outbox rows to NATS JetStream (stream `SOKO`, deduplicated by message id). A durable consumer appends them to `events`, which feeds the dashboard activity feed.
- The Rust matcher runs one transaction per batch (default every 20 s): spoil expired lots, score risk, expire stale proposals, match, dispatch. `FOR UPDATE SKIP LOCKED` keeps it from fighting the API.
- Redis holds the transporter geo-index (`GEOADD`/`GEOSEARCH`), the 3 s stats cache, idempotency replays and USSD retry markers.

Lifecycle: `proposed → accepted (escrow held) → picked_up → delivered (escrow released)`. Declining or letting a proposal go stale returns the quantities to the pool and frees the vehicle.

## API

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/lots`, `/api/orders`, `/api/matches`, `/api/transporters`, `/api/warehouses`, `/api/events`, `/api/stats`, `/api/crops` | Reads |
| POST | `/api/lots` | List produce (upserts the farmer by phone) |
| POST | `/api/orders` | Post demand (upserts the buyer by phone) |
| POST | `/api/lots/{id}/store` | Reserve nearest cold room; stretches remaining shelf life 2.5x |
| POST | `/api/matches/{id}/accept` `pickup` `deliver` `decline` | Lifecycle transitions |
| POST | `/api/transporters`, `/api/transporters/{id}/location` | Register a vehicle, send a GPS ping |
| GET | `/api/transporters/nearby?lat=&lng=&radius_km=` | Redis geo search |
| POST | `/ussd` | Africa's Talking style callback (`sessionId`, `phoneNumber`, `text`) |

Send an `Idempotency-Key` header on POSTs that create things; a repeat returns the stored response.

Try USSD without a gateway:

```
curl -d "sessionId=s1&phoneNumber=%2B254700000009&text=1*1*300*1*1" localhost:8080/ussd
```

## Known gaps before production

- No authentication or roles yet. Add token auth at the gateway and scope each endpoint by role.
- `mockPayments` only logs. Implement the `Payments` interface against M-Pesa Daraja (STK push, B2C, reversals) with callback handling.
- Quality disputes need photo evidence and a grading workflow on delivery.
- Matching uses straight-line distance and a fixed 45 km/h. Swap in road routing (OSRM or Valhalla) and weather-aware risk.
- Dashboard polls every 4 s; move to SSE or WebSockets from the `events` stream.
- Idempotency has a small first-use race; use `SETNX` as a lock for strict guarantees.
