-- SokoLink schema. Quantities in kg, money in KES, distances in km.

CREATE TABLE crops (
  name             text PRIMARY KEY,
  shelf_life_hours float8 NOT NULL CHECK (shelf_life_hours > 0),
  ref_price_kes    float8 NOT NULL CHECK (ref_price_kes > 0)
);

CREATE TABLE farmers (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL,
  phone      text NOT NULL UNIQUE,
  lat        float8 NOT NULL,
  lng        float8 NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE buyers (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL,
  phone      text NOT NULL UNIQUE,
  lat        float8 NOT NULL,
  lng        float8 NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE transporters (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name        text NOT NULL,
  phone       text NOT NULL UNIQUE,
  vehicle     text NOT NULL,
  capacity_kg float8 NOT NULL CHECK (capacity_kg > 0),
  lat         float8 NOT NULL,
  lng         float8 NOT NULL,
  available   boolean NOT NULL DEFAULT true
);

CREATE TABLE warehouses (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name        text NOT NULL,
  lat         float8 NOT NULL,
  lng         float8 NOT NULL,
  capacity_kg float8 NOT NULL,
  reserved_kg float8 NOT NULL DEFAULT 0 CHECK (reserved_kg >= 0),
  cold        boolean NOT NULL DEFAULT false,
  CHECK (reserved_kg <= capacity_kg)
);

CREATE TABLE lots (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  farmer_id    uuid NOT NULL REFERENCES farmers(id),
  crop         text NOT NULL REFERENCES crops(name),
  quantity_kg  float8 NOT NULL CHECK (quantity_kg > 0),
  remaining_kg float8 NOT NULL CHECK (remaining_kg >= 0),
  grade        text NOT NULL CHECK (grade IN ('A','B','C')),
  status       text NOT NULL DEFAULT 'open'
               CHECK (status IN ('open','matched','in_transit','delivered','spoiled')),
  lat          float8 NOT NULL,
  lng          float8 NOT NULL,
  harvested_at timestamptz NOT NULL,
  expires_at   timestamptz NOT NULL,
  risk         float8 NOT NULL DEFAULT 0,
  stored_in    uuid REFERENCES warehouses(id),
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX lots_open_expiry ON lots (expires_at) WHERE status = 'open';

CREATE TABLE orders (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  buyer_id         uuid NOT NULL REFERENCES buyers(id),
  crop             text NOT NULL REFERENCES crops(name),
  quantity_kg      float8 NOT NULL CHECK (quantity_kg > 0),
  remaining_kg     float8 NOT NULL CHECK (remaining_kg >= 0),
  filled_kg        float8 NOT NULL DEFAULT 0,
  max_price_per_kg float8 NOT NULL CHECK (max_price_per_kg > 0),
  min_grade        text NOT NULL CHECK (min_grade IN ('A','B','C')),
  lat              float8 NOT NULL,
  lng              float8 NOT NULL,
  needed_by        timestamptz NOT NULL,
  status           text NOT NULL DEFAULT 'open'
                   CHECK (status IN ('open','matched','fulfilled','cancelled')),
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX orders_open ON orders (crop) WHERE status = 'open';

CREATE TABLE matches (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  lot_id         uuid NOT NULL REFERENCES lots(id),
  order_id       uuid NOT NULL REFERENCES orders(id),
  transporter_id uuid REFERENCES transporters(id),
  quantity_kg    float8 NOT NULL CHECK (quantity_kg > 0),
  price_per_kg   float8 NOT NULL,
  distance_km    float8 NOT NULL,
  eta_hours      float8 NOT NULL,
  score          float8 NOT NULL,
  status         text NOT NULL DEFAULT 'proposed'
                 CHECK (status IN ('proposed','accepted','picked_up','delivered','cancelled')),
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX matches_status ON matches (status);

CREATE TABLE escrow (
  match_id   uuid PRIMARY KEY REFERENCES matches(id),
  amount_kes float8 NOT NULL,
  status     text NOT NULL CHECK (status IN ('held','released','refunded')),
  created_at timestamptz NOT NULL DEFAULT now(),
  settled_at timestamptz
);

-- Transactional outbox: state change and event commit together,
-- the Go relay publishes to NATS JetStream afterwards.
CREATE TABLE outbox (
  id         bigserial PRIMARY KEY,
  subject    text NOT NULL,
  payload    jsonb NOT NULL,
  published  boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbox_unpublished ON outbox (id) WHERE NOT published;

-- Audit log fed by a JetStream consumer; outbox_id makes redelivery harmless.
CREATE TABLE events (
  id         bigserial PRIMARY KEY,
  outbox_id  bigint UNIQUE,
  subject    text NOT NULL,
  payload    jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
