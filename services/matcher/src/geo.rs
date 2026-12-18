const EARTH_RADIUS_KM: f64 = 6371.0;

/// Great-circle distance between two points, in kilometres.
pub fn haversine_km(lat1: f64, lng1: f64, lat2: f64, lng2: f64) -> f64 {
    let (p1, p2) = (lat1.to_radians(), lat2.to_radians());
    let dphi = (lat2 - lat1).to_radians();
    let dlambda = (lng2 - lng1).to_radians();
    let a = (dphi / 2.0).sin().powi(2) + p1.cos() * p2.cos() * (dlambda / 2.0).sin().powi(2);
    2.0 * EARTH_RADIUS_KM * a.sqrt().asin()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn kisumu_to_nairobi_is_about_265km() {
        let d = haversine_km(-0.0917, 34.7680, -1.2833, 36.8219);
        assert!((d - 265.0).abs() < 15.0, "got {d}");
    }

    #[test]
    fn same_point_is_zero() {
        assert!(haversine_km(1.0, 1.0, 1.0, 1.0) < 1e-9);
    }
}
