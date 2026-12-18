mod engine;
mod geo;

use anyhow::Result;
use chrono::Utc;
use engine::{dispatch, plan, spoilage_risk, Lot, Order, Pending, Transporter};
use serde_json::{json, Value};
use sqlx::{postgres::PgPoolOptions, PgPool, Postgres, Row, Transaction};
use std::time::Duration;
use tracing::{error, info};
use uuid::Uuid;

/// Risk level at which a lot triggers an at-risk event.
const RISK_ALERT: f64 = 0.7;

#[derive(Default, Debug)]
struct Stats {
    spoiled: usize,
    alerts: usize,
    expired: i64,
    proposed: usize,
    dispatched: usize,
}

#[tokio::main]
async fn main() -> Result<()> {
    tracing_subscriber::fmt()
        .with_env_filter(tracing_subscriber::EnvFilter::try_from_default_env().unwrap_or_else(|_| "info".into()))
        .init();

    let url = std::env::var("DATABASE_URL")
        .unwrap_or_else(|_| "postgres://soko:soko@localhost:5432/sokolink".into());
    let interval: u64 = std::env::var("MATCH_INTERVAL_SECS").ok().and_then(|v| v.parse().ok()).unwrap_or(30);
    let ttl_min: i32 = std::env::var("PROPOSAL_TTL_MINUTES").ok().and_then(|v| v.parse().ok()).unwrap_or(15);

    let pool = PgPoolOptions::new().max_connections(4).connect(&url).await?;
    info!("matcher started: batch every {interval}s, proposal ttl {ttl_min}m");

    let mut ticker = tokio::time::interval(Duration::from_secs(interval));
    loop {
        tokio::select! {
            _ = ticker.tick() => {
                match run_cycle(&pool, ttl_min).await {
                    Ok(s) => info!("cycle done: {s:?}"),
                    Err(e) => error!("cycle failed: {e:#}"),
                }
            }
            _ = tokio::signal::ctrl_c() => { info!("shutting down"); return Ok(()); }
        }
    }
}

async fn emit(tx: &mut Transaction<'_, Postgres>, subject: &str, payload: Value) -> Result<()> {
    sqlx::query("INSERT INTO outbox(subject, payload) VALUES ($1, $2)")
        .bind(subject)
        .bind(payload)
        .execute(&mut **tx)
        .await?;
    Ok(())
}

/// One atomic batch: spoilage sweep, risk scoring, stale-proposal expiry, matching, dispatch.
async fn run_cycle(pool: &PgPool, ttl_min: i32) -> Result<Stats> {
    let mut tx = pool.begin().await?;
    let mut st = Stats::default();
    let now = Utc::now();

    // 1. Lots whose clock ran out are written off.
    let spoiled = sqlx::query(
        "UPDATE lots SET status = 'spoiled', risk = 1 \
         WHERE status = 'open' AND expires_at <= now() RETURNING id, crop, remaining_kg",
    )
    .fetch_all(&mut *tx)
    .await?;
    for r in &spoiled {
        let payload = json!({
            "lot_id": r.get::<Uuid, _>("id").to_string(),
            "crop": r.get::<String, _>("crop"),
            "kg": r.get::<f64, _>("remaining_kg"),
        });
        emit(&mut tx, "lot.spoiled", payload).await?;
    }
    st.spoiled = spoiled.len();

    // 2. Score spoilage risk for everything still open.
    let rows = sqlx::query(
        "SELECT l.id, l.crop, l.grade, l.risk, l.expires_at, c.shelf_life_hours \
         FROM lots l JOIN crops c ON c.name = l.crop \
         WHERE l.status = 'open' AND l.remaining_kg > 0",
    )
    .fetch_all(&mut *tx)
    .await?;
    for r in &rows {
        let id: Uuid = r.get("id");
        let old: f64 = r.get("risk");
        let hours_left = (r.get::<chrono::DateTime<Utc>, _>("expires_at") - now).num_seconds() as f64 / 3600.0;
        let new = spoilage_risk(hours_left, r.get("shelf_life_hours"), &r.get::<String, _>("grade"));
        if (new - old).abs() > 0.005 {
            sqlx::query("UPDATE lots SET risk = $2 WHERE id = $1")
                .bind(id)
                .bind(new)
                .execute(&mut *tx)
                .await?;
        }
        if old < RISK_ALERT && new >= RISK_ALERT {
            let payload = json!({
                "lot_id": id.to_string(),
                "crop": r.get::<String, _>("crop"),
                "hours_left": hours_left,
                "risk": new,
            });
            emit(&mut tx, "lot.at_risk", payload).await?;
            st.alerts += 1;
        }
    }

    // 3. Proposals nobody acted on go back into the pool.
    st.expired = sqlx::query_scalar(
        "WITH stale AS ( \
           UPDATE matches SET status = 'cancelled', updated_at = now() \
           WHERE status = 'proposed' AND created_at < now() - make_interval(mins => $1) \
           RETURNING lot_id, order_id, transporter_id, quantity_kg), \
         l AS ( \
           UPDATE lots SET remaining_kg = remaining_kg + s.q, status = 'open' \
           FROM (SELECT lot_id, SUM(quantity_kg) AS q FROM stale GROUP BY lot_id) s \
           WHERE lots.id = s.lot_id AND lots.status IN ('open','matched') RETURNING 1), \
         o AS ( \
           UPDATE orders SET remaining_kg = remaining_kg + s.q, status = 'open' \
           FROM (SELECT order_id, SUM(quantity_kg) AS q FROM stale GROUP BY order_id) s \
           WHERE orders.id = s.order_id AND orders.status IN ('open','matched') RETURNING 1), \
         t AS ( \
           UPDATE transporters SET available = true \
           WHERE id IN (SELECT transporter_id FROM stale WHERE transporter_id IS NOT NULL) RETURNING 1) \
         SELECT count(*) FROM stale",
    )
    .bind(ttl_min)
    .fetch_one(&mut *tx)
    .await?;

    // 4. Load the open book. SKIP LOCKED keeps us out of the API's way.
    let lots: Vec<Lot> = sqlx::query(
        "SELECT l.id, l.crop, l.remaining_kg, l.grade, l.lat, l.lng, l.expires_at, \
                c.shelf_life_hours, c.ref_price_kes \
         FROM lots l JOIN crops c ON c.name = l.crop \
         WHERE l.status = 'open' AND l.remaining_kg > 0.5 AND l.expires_at > now() \
         FOR UPDATE OF l SKIP LOCKED",
    )
    .fetch_all(&mut *tx)
    .await?
    .iter()
    .map(|r| Lot {
        id: r.get("id"),
        crop: r.get("crop"),
        remaining_kg: r.get("remaining_kg"),
        grade: r.get("grade"),
        lat: r.get("lat"),
        lng: r.get("lng"),
        expires_at: r.get("expires_at"),
        shelf_life_hours: r.get("shelf_life_hours"),
        ref_price: r.get("ref_price_kes"),
    })
    .collect();

    let orders: Vec<Order> = sqlx::query(
        "SELECT id, crop, remaining_kg, max_price_per_kg, min_grade, lat, lng, needed_by \
         FROM orders WHERE status = 'open' AND remaining_kg > 0.5 AND needed_by > now() \
         FOR UPDATE SKIP LOCKED",
    )
    .fetch_all(&mut *tx)
    .await?
    .iter()
    .map(|r| Order {
        id: r.get("id"),
        crop: r.get("crop"),
        remaining_kg: r.get("remaining_kg"),
        max_price: r.get("max_price_per_kg"),
        min_grade: r.get("min_grade"),
        lat: r.get("lat"),
        lng: r.get("lng"),
        needed_by: r.get("needed_by"),
    })
    .collect();

    let free = load_free_transporters(&mut tx).await?;

    // 5. Plan and persist.
    let proposals = plan(now, &lots, &orders, &free);
    for p in &proposals {
        let match_id: Uuid = sqlx::query_scalar(
            "INSERT INTO matches(lot_id, order_id, transporter_id, quantity_kg, price_per_kg, \
                                 distance_km, eta_hours, score) \
             VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id",
        )
        .bind(p.lot_id)
        .bind(p.order_id)
        .bind(p.transporter_id)
        .bind(p.quantity_kg)
        .bind(p.price_per_kg)
        .bind(p.distance_km)
        .bind(p.eta_hours)
        .bind(p.score)
        .fetch_one(&mut *tx)
        .await?;

        sqlx::query(
            "UPDATE lots SET \
               status = CASE WHEN remaining_kg - $2 <= 0.5 THEN 'matched' ELSE 'open' END, \
               remaining_kg = CASE WHEN remaining_kg - $2 <= 0.5 THEN 0 ELSE remaining_kg - $2 END \
             WHERE id = $1",
        )
        .bind(p.lot_id)
        .bind(p.quantity_kg)
        .execute(&mut *tx)
        .await?;

        sqlx::query(
            "UPDATE orders SET \
               status = CASE WHEN remaining_kg - $2 <= 0.5 THEN 'matched' ELSE 'open' END, \
               remaining_kg = CASE WHEN remaining_kg - $2 <= 0.5 THEN 0 ELSE remaining_kg - $2 END \
             WHERE id = $1",
        )
        .bind(p.order_id)
        .bind(p.quantity_kg)
        .execute(&mut *tx)
        .await?;

        if let Some(t) = p.transporter_id {
            sqlx::query("UPDATE transporters SET available = false WHERE id = $1")
                .bind(t)
                .execute(&mut *tx)
                .await?;
        }

        let crop = lots.iter().find(|l| l.id == p.lot_id).map(|l| l.crop.clone()).unwrap_or_default();
        emit(
            &mut tx,
            "match.proposed",
            json!({
                "match_id": match_id.to_string(),
                "crop": crop,
                "kg": p.quantity_kg,
                "price_per_kg": p.price_per_kg,
                "distance_km": p.distance_km,
                "transporter_id": p.transporter_id.map(|t| t.to_string()),
            }),
        )
        .await?;
    }
    st.proposed = proposals.len();

    // 6. Matches still waiting for a vehicle.
    let pending: Vec<Pending> = sqlx::query(
        "SELECT m.id, m.quantity_kg, l.lat, l.lng FROM matches m JOIN lots l ON l.id = m.lot_id \
         WHERE m.status = 'proposed' AND m.transporter_id IS NULL ORDER BY m.created_at",
    )
    .fetch_all(&mut *tx)
    .await?
    .iter()
    .map(|r| Pending {
        match_id: r.get("id"),
        lat: r.get("lat"),
        lng: r.get("lng"),
        quantity_kg: r.get("quantity_kg"),
    })
    .collect();

    if !pending.is_empty() {
        let free = load_free_transporters(&mut tx).await?;
        for (match_id, transporter_id) in dispatch(&pending, &free) {
            sqlx::query("UPDATE matches SET transporter_id = $2, updated_at = now() WHERE id = $1")
                .bind(match_id)
                .bind(transporter_id)
                .execute(&mut *tx)
                .await?;
            sqlx::query("UPDATE transporters SET available = false WHERE id = $1")
                .bind(transporter_id)
                .execute(&mut *tx)
                .await?;
            emit(
                &mut tx,
                "match.dispatched",
                json!({ "match_id": match_id.to_string(), "transporter_id": transporter_id.to_string() }),
            )
            .await?;
            st.dispatched += 1;
        }
    }

    tx.commit().await?;
    Ok(st)
}

async fn load_free_transporters(tx: &mut Transaction<'_, Postgres>) -> Result<Vec<Transporter>> {
    let rows = sqlx::query(
        "SELECT id, capacity_kg, lat, lng FROM transporters WHERE available FOR UPDATE SKIP LOCKED",
    )
    .fetch_all(&mut **tx)
    .await?;
    Ok(rows
        .iter()
        .map(|r| Transporter {
            id: r.get("id"),
            capacity_kg: r.get("capacity_kg"),
            lat: r.get("lat"),
            lng: r.get("lng"),
        })
        .collect())
}
