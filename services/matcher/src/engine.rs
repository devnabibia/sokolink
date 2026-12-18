//! Pure matching, dispatch and spoilage-risk logic. No I/O, so it is easy to test.

use crate::geo::haversine_km;
use chrono::{DateTime, Duration, Utc};
use uuid::Uuid;

/// Average road speed used for ETAs on rural Kenyan roads.
pub const AVG_SPEED_KMH: f64 = 45.0;
/// Transit may consume at most this share of a lot's remaining shelf life.
pub const SAFETY_MARGIN: f64 = 0.7;

#[derive(Clone, Debug)]
pub struct Lot {
    pub id: Uuid,
    pub crop: String,
    pub remaining_kg: f64,
    pub grade: String,
    pub lat: f64,
    pub lng: f64,
    pub expires_at: DateTime<Utc>,
    pub shelf_life_hours: f64,
    pub ref_price: f64,
}

#[derive(Clone, Debug)]
pub struct Order {
    pub id: Uuid,
    pub crop: String,
    pub remaining_kg: f64,
    pub max_price: f64,
    pub min_grade: String,
    pub lat: f64,
    pub lng: f64,
    pub needed_by: DateTime<Utc>,
}

#[derive(Clone, Debug)]
pub struct Transporter {
    pub id: Uuid,
    pub capacity_kg: f64,
    pub lat: f64,
    pub lng: f64,
}

#[derive(Clone, Debug)]
pub struct Proposal {
    pub lot_id: Uuid,
    pub order_id: Uuid,
    pub transporter_id: Option<Uuid>,
    pub quantity_kg: f64,
    pub price_per_kg: f64,
    pub distance_km: f64,
    pub eta_hours: f64,
    pub score: f64,
}

#[derive(Clone, Debug)]
pub struct Pending {
    pub match_id: Uuid,
    pub lat: f64,
    pub lng: f64,
    pub quantity_kg: f64,
}

fn grade_rank(g: &str) -> u8 {
    match g {
        "A" => 0,
        "B" => 1,
        _ => 2,
    }
}

fn grade_price_factor(g: &str) -> f64 {
    match g {
        "A" => 1.10,
        "C" => 0.85,
        _ => 1.0,
    }
}

fn hours_between(from: DateTime<Utc>, to: DateTime<Utc>) -> f64 {
    (to - from).num_seconds() as f64 / 3600.0
}

/// 0.0 (fresh) .. 1.0 (spoiled). Rises faster as the shelf-life clock runs out;
/// grade C produce degrades faster than grade A.
pub fn spoilage_risk(hours_left: f64, shelf_life_hours: f64, grade: &str) -> f64 {
    if hours_left <= 0.0 {
        return 1.0;
    }
    let used = 1.0 - (hours_left / shelf_life_hours).clamp(0.0, 1.0);
    let grade_factor = match grade {
        "A" => 0.9,
        "C" => 1.2,
        _ => 1.0,
    };
    (used.powf(1.5) * grade_factor).clamp(0.0, 1.0)
}

/// Nearest free vehicle that carries the whole load. If none can, the largest
/// free vehicle takes a partial load. Returns the vehicle and the quantity it takes.
fn assign(free: &mut Vec<Transporter>, lat: f64, lng: f64, qty: f64) -> (Option<Uuid>, f64) {
    let dist = |t: &Transporter| haversine_km(lat, lng, t.lat, t.lng);
    let fit = free
        .iter()
        .enumerate()
        .filter(|(_, t)| t.capacity_kg >= qty)
        .min_by(|a, b| dist(a.1).total_cmp(&dist(b.1)))
        .map(|(i, _)| i);
    if let Some(i) = fit {
        let t = free.swap_remove(i);
        return (Some(t.id), qty);
    }
    let largest = free
        .iter()
        .enumerate()
        .max_by(|a, b| a.1.capacity_kg.total_cmp(&b.1.capacity_kg))
        .map(|(i, _)| i);
    match largest {
        Some(i) => {
            let t = free.swap_remove(i);
            (Some(t.id), qty.min(t.capacity_kg))
        }
        None => (None, qty),
    }
}

/// One rolling-batch pass: most perishable lots choose first, each takes its best-scoring order.
pub fn plan(
    now: DateTime<Utc>,
    lots: &[Lot],
    orders: &[Order],
    transporters: &[Transporter],
) -> Vec<Proposal> {
    let mut lots = lots.to_vec();
    lots.sort_by_key(|l| l.expires_at);
    let mut orders = orders.to_vec();
    let mut free = transporters.to_vec();
    let mut out = Vec::new();

    for lot in &mut lots {
        let hours_left = hours_between(now, lot.expires_at);
        if hours_left <= 0.0 {
            continue;
        }
        let urgency = (1.0 - hours_left / lot.shelf_life_hours).clamp(0.0, 1.0);

        while lot.remaining_kg > 0.5 {
            // (order index, score, distance, eta, price)
            let mut best: Option<(usize, f64, f64, f64, f64)> = None;

            for (i, o) in orders.iter().enumerate() {
                if o.crop != lot.crop || o.remaining_kg < 1.0 {
                    continue;
                }
                if grade_rank(&lot.grade) > grade_rank(&o.min_grade) {
                    continue;
                }
                let dist = haversine_km(lot.lat, lot.lng, o.lat, o.lng);
                let eta = dist / AVG_SPEED_KMH;
                if eta > hours_left * SAFETY_MARGIN {
                    continue;
                }
                if now + Duration::seconds((eta * 3600.0) as i64) > o.needed_by {
                    continue;
                }
                // Reference price by grade, with a clearance discount as the clock runs down.
                let price = lot.ref_price * grade_price_factor(&lot.grade) * (1.0 - 0.15 * urgency);
                if price > o.max_price {
                    continue;
                }
                let qty = lot.remaining_kg.min(o.remaining_kg);
                let proximity = 1.0 / (1.0 + dist / 100.0);
                let fill = qty / lot.remaining_kg;
                let score = 0.40 * urgency + 0.25 * proximity + 0.20 * fill + 0.15 * (price / o.max_price);
                if best.map_or(true, |b| score > b.1) {
                    best = Some((i, score, dist, eta, price));
                }
            }

            let Some((i, score, dist, eta, price)) = best else { break };
            let qty = lot.remaining_kg.min(orders[i].remaining_kg);
            let (transporter_id, qty) = assign(&mut free, lot.lat, lot.lng, qty);
            // Do not create phantom matches when the available fleet is exhausted.
            // A partial load may be assigned to the largest truck; the remainder
            // waits for a later matcher cycle when another vehicle becomes free.
            if transporter_id.is_none() {
                break;
            }

            lot.remaining_kg -= qty;
            orders[i].remaining_kg -= qty;
            out.push(Proposal {
                lot_id: lot.id,
                order_id: orders[i].id,
                transporter_id,
                quantity_kg: qty,
                price_per_kg: price,
                distance_km: dist,
                eta_hours: eta,
                score,
            });
        }
    }
    out
}

/// Give vehicles to matches that were proposed while the fleet was fully booked.
pub fn dispatch(pending: &[Pending], free: &[Transporter]) -> Vec<(Uuid, Uuid)> {
    let mut free = free.to_vec();
    let mut out = Vec::new();
    for p in pending {
        let dist = |t: &Transporter| haversine_km(p.lat, p.lng, t.lat, t.lng);
        let pick = free
            .iter()
            .enumerate()
            .filter(|(_, t)| t.capacity_kg >= p.quantity_kg)
            .min_by(|a, b| dist(a.1).total_cmp(&dist(b.1)))
            .map(|(i, _)| i);
        if let Some(i) = pick {
            out.push((p.match_id, free.swap_remove(i).id));
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn lot(crop: &str, kg: f64, hours_left: f64, now: DateTime<Utc>) -> Lot {
        Lot {
            id: Uuid::new_v4(),
            crop: crop.into(),
            remaining_kg: kg,
            grade: "B".into(),
            lat: -0.0917,
            lng: 34.7680,
            expires_at: now + Duration::seconds((hours_left * 3600.0) as i64),
            shelf_life_hours: 96.0,
            ref_price: 70.0,
        }
    }

    fn order(crop: &str, kg: f64, now: DateTime<Utc>) -> Order {
        Order {
            id: Uuid::new_v4(),
            crop: crop.into(),
            remaining_kg: kg,
            max_price: 90.0,
            min_grade: "B".into(),
            lat: -0.1128,
            lng: 34.7503,
            needed_by: now + Duration::hours(24),
        }
    }

    fn truck(cap: f64) -> Transporter {
        Transporter { id: Uuid::new_v4(), capacity_kg: cap, lat: -0.09, lng: 34.77 }
    }

    #[test]
    fn most_perishable_lot_gets_the_scarce_order() {
        let now = Utc::now();
        let urgent = lot("Tomatoes", 400.0, 10.0, now);
        let relaxed = lot("Tomatoes", 400.0, 80.0, now);
        let o = order("Tomatoes", 400.0, now);
        let plan = plan(now, &[relaxed, urgent.clone()], &[o], &[truck(1000.0)]);
        assert_eq!(plan.len(), 1);
        assert_eq!(plan[0].lot_id, urgent.id);
    }

    #[test]
    fn rejects_when_transit_would_eat_the_shelf_life() {
        let now = Utc::now();
        let l = lot("Tomatoes", 100.0, 0.2, now); // 12 minutes left
        let mut o = order("Tomatoes", 100.0, now);
        o.lat = -1.2833; // Nairobi, ~265 km away
        o.lng = 36.8219;
        assert!(plan(now, &[l], &[o], &[truck(500.0)]).is_empty());
    }

    #[test]
    fn splits_a_lot_across_orders_and_vehicles() {
        let now = Utc::now();
        let l = lot("Kale", 1000.0, 30.0, now);
        let orders = [order("Kale", 600.0, now), order("Kale", 600.0, now)];
        let out = plan(now, &[l], &orders, &[truck(2000.0), truck(2000.0)]);
        let total: f64 = out.iter().map(|p| p.quantity_kg).sum();
        assert_eq!(out.len(), 2);
        assert!((total - 1000.0).abs() < 1e-6);
        assert!(out.iter().all(|p| p.transporter_id.is_some()));
    }

    #[test]
    fn caps_load_to_largest_vehicle_when_nothing_fits() {
        let now = Utc::now();
        let l = lot("Tomatoes", 3000.0, 40.0, now);
        let o = order("Tomatoes", 3000.0, now);
        let out = plan(now, &[l], &[o], &[truck(1000.0)]);
        assert_eq!(out.len(), 1);
        assert!((out[0].quantity_kg - 1000.0).abs() < 1e-6);
    }

    #[test]
    fn does_not_create_unassigned_matches_when_fleet_is_empty() {
        let now = Utc::now();
        let l = lot("Tomatoes", 500.0, 40.0, now);
        let o = order("Tomatoes", 500.0, now);
        assert!(plan(now, &[l], &[o], &[]).is_empty());
    }

    #[test]
    fn risk_rises_as_time_runs_out() {
        let early = spoilage_risk(90.0, 96.0, "B");
        let late = spoilage_risk(10.0, 96.0, "B");
        assert!(early < late);
        assert_eq!(spoilage_risk(0.0, 96.0, "B"), 1.0);
        assert!(spoilage_risk(20.0, 96.0, "C") > spoilage_risk(20.0, 96.0, "A"));
    }
}
