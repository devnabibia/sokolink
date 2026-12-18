package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	// Liveness is deliberately dependency-free so the platform can distinguish a
	// running process from a process whose backing services are unavailable.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "alive"})
	})
	// Readiness checks every dependency required to serve normal API traffic.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		checks := map[string]string{}
		status := http.StatusOK
		if err := a.db.Ping(ctx); err != nil {
			checks["postgres"] = "unavailable"
			status = http.StatusServiceUnavailable
		} else {
			checks["postgres"] = "ok"
		}
		if err := a.rdb.Ping(ctx).Err(); err != nil {
			checks["redis"] = "unavailable"
			status = http.StatusServiceUnavailable
		} else {
			checks["redis"] = "ok"
		}
		if _, err := a.js.StreamInfo("SOKO"); err != nil {
			checks["nats"] = "unavailable"
			status = http.StatusServiceUnavailable
		} else {
			checks["nats"] = "ok"
		}
		result := map[string]any{"status": "ready", "checks": checks}
		if status != http.StatusOK {
			result["status"] = "not_ready"
		}
		writeJSON(w, status, result)
	})

	mux.HandleFunc("GET /api/crops", a.listJSON(`SELECT name, shelf_life_hours, ref_price_kes FROM crops ORDER BY name`))
	mux.HandleFunc("GET /api/lots", a.listJSON(`
		SELECT l.id::text, f.name AS farmer, l.crop, l.quantity_kg, l.remaining_kg, l.grade, l.status,
		       l.harvested_at, l.expires_at, l.risk, w.name AS stored_at,
		       GREATEST(EXTRACT(EPOCH FROM (l.expires_at - now())) / 3600, 0)::float8 AS hours_left,
		       c.shelf_life_hours
		FROM lots l JOIN farmers f ON f.id = l.farmer_id JOIN crops c ON c.name = l.crop
		LEFT JOIN warehouses w ON w.id = l.stored_in
		ORDER BY (l.status IN ('spoiled','delivered')), l.expires_at LIMIT 200`))
	mux.HandleFunc("POST /api/lots", a.postLot)
	mux.HandleFunc("POST /api/lots/{id}/store", a.storeLot)

	mux.HandleFunc("GET /api/orders", a.listJSON(`
		SELECT o.id::text, b.name AS buyer, o.crop, o.quantity_kg, o.remaining_kg, o.filled_kg,
		       o.max_price_per_kg, o.min_grade, o.status, o.needed_by
		FROM orders o JOIN buyers b ON b.id = o.buyer_id ORDER BY o.created_at DESC LIMIT 200`))
	mux.HandleFunc("POST /api/orders", a.postOrder)

	mux.HandleFunc("GET /api/payments", a.listPayments)
	mux.HandleFunc("GET /api/settlements", a.listSettlements)
	mux.HandleFunc("POST /api/settlements/{id}/confirm", a.confirmSettlement)
	mux.HandleFunc("POST /api/settlements/{id}/dispatch", a.dispatchB2C)
	mux.HandleFunc("POST /api/settlements/{id}/status-query", a.requestB2CStatus)
	mux.HandleFunc("GET /api/matches", a.listJSON(`
		SELECT m.id::text, m.status, l.crop, m.quantity_kg, m.price_per_kg,
		       (m.quantity_kg * m.price_per_kg)::float8 AS amount_kes,
		       m.distance_km, m.eta_hours, m.score, m.created_at,
		       f.name AS farmer, b.name AS buyer, t.name AS transporter, e.status AS escrow_status
		FROM matches m
		JOIN lots l ON l.id = m.lot_id JOIN farmers f ON f.id = l.farmer_id
		JOIN orders o ON o.id = m.order_id JOIN buyers b ON b.id = o.buyer_id
		LEFT JOIN transporters t ON t.id = m.transporter_id
		LEFT JOIN escrow e ON e.match_id = m.id
		ORDER BY (m.status IN ('delivered','cancelled')), m.created_at DESC LIMIT 100`))
	mux.HandleFunc("POST /api/matches/{id}/accept", a.acceptMatch)
	mux.HandleFunc("POST /api/matches/{id}/pickup", a.pickupMatch)
	mux.HandleFunc("POST /api/matches/{id}/deliver", a.deliverMatch)
	mux.HandleFunc("POST /api/matches/{id}/decline", a.declineMatch)

	mux.HandleFunc("GET /api/transporters", a.listJSON(`
		SELECT id::text, name, concat('••••', right(phone, 4)) AS phone, vehicle, capacity_kg, available, lat, lng FROM transporters ORDER BY name`))
	mux.HandleFunc("POST /api/transporters", a.postTransporter)
	mux.HandleFunc("POST /api/transporters/{id}/location", a.postLocation)
	mux.HandleFunc("GET /api/transporters/nearby", a.nearbyTransporters)
	mux.HandleFunc("GET /api/warehouses", a.listJSON(`
		SELECT id::text, name, lat, lng, capacity_kg, reserved_kg, cold FROM warehouses ORDER BY name`))

	mux.HandleFunc("GET /api/stats", a.stats)
	mux.HandleFunc("GET /api/events", a.listJSON(`
		SELECT id, subject, payload, created_at FROM events ORDER BY id DESC LIMIT 40`))

	mux.HandleFunc("POST /ussd", a.ussd)

	return cors(idempotency(a.rdb, mux))
}

func validGrade(g string) bool { return g == "A" || g == "B" || g == "C" }

// ---------- lots ----------

type LotInput struct {
	FarmerName  string     `json:"farmer_name"`
	FarmerPhone string     `json:"farmer_phone"`
	Crop        string     `json:"crop"`
	QuantityKg  float64    `json:"quantity_kg"`
	Grade       string     `json:"grade"`
	Lat         float64    `json:"lat"`
	Lng         float64    `json:"lng"`
	HarvestedAt *time.Time `json:"harvested_at"`
}

func (a *App) createLot(ctx context.Context, userID string, in LotInput) (string, error) {
	if in.FarmerPhone == "" || in.Crop == "" || in.QuantityKg <= 0 {
		return "", badInput("farmer_phone, crop and a positive quantity_kg are required")
	}
	if in.Grade == "" {
		in.Grade = "B"
	}
	if !validGrade(in.Grade) {
		return "", badInput("grade must be A, B or C")
	}
	if in.FarmerName == "" {
		in.FarmerName = in.FarmerPhone
	}
	harvested := time.Now()
	if in.HarvestedAt != nil {
		harvested = *in.HarvestedAt
	}

	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	var shelf float64
	if err := tx.QueryRow(ctx, `SELECT shelf_life_hours FROM crops WHERE name = $1`, in.Crop).Scan(&shelf); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", badInput("unknown crop")
		}
		return "", err
	}
	var farmerID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO farmers(name, phone, lat, lng, user_id) VALUES ($1, $2, $3, $4, $5::uuid)
		ON CONFLICT (phone) DO UPDATE SET name = EXCLUDED.name, lat = EXCLUDED.lat, lng = EXCLUDED.lng
		WHERE farmers.user_id = EXCLUDED.user_id
		RETURNING id::text`, in.FarmerName, in.FarmerPhone, in.Lat, in.Lng, userID).Scan(&farmerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) { return "", badInput("that farmer phone is already linked to another or unverified profile") }
		return "", err
	}
	expires := harvested.Add(time.Duration(shelf * float64(time.Hour)))
	var lotID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO lots(farmer_id, crop, quantity_kg, remaining_kg, grade, lat, lng, harvested_at, expires_at)
		VALUES ($1::uuid, $2, $3, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
		farmerID, in.Crop, in.QuantityKg, in.Grade, in.Lat, in.Lng, harvested, expires).Scan(&lotID); err != nil {
		return "", err
	}
	if err := emit(ctx, tx, "lot.listed", map[string]any{
		"lot_id": lotID, "crop": in.Crop, "kg": in.QuantityKg, "grade": in.Grade, "farmer": in.FarmerName,
	}); err != nil {
		return "", err
	}
	return lotID, tx.Commit(ctx)
}

func (a *App) postLot(w http.ResponseWriter, r *http.Request) {
	var in LotInput
	if err := readJSON(r, &in); err != nil {
		fail(w, err)
		return
	}
	id, err := a.createLot(r.Context(), currentClaims(r).UserID, in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// storeLot moves a lot into the nearest cold room with spare capacity, which slows spoilage.
// Cold storage is modelled as stretching the remaining shelf life by 2.5x.
func (a *App) storeLot(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var crop string
	var kg, lat, lng float64
	err = tx.QueryRow(ctx, `SELECT crop, remaining_kg, lat, lng FROM lots
		WHERE id = $1::uuid AND status = 'open' AND stored_in IS NULL AND remaining_kg > 0
		  AND farmer_id = (SELECT id FROM farmers WHERE user_id = $2::uuid) FOR UPDATE`,
		r.PathValue("id"), currentClaims(r).UserID).Scan(&crop, &kg, &lat, &lng)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			conflict(w, "lot is not open, is already in storage, or has nothing left to store")
			return
		}
		fail(w, err)
		return
	}
	var whID, whName string
	err = tx.QueryRow(ctx, `SELECT id::text, name FROM warehouses
		WHERE cold AND capacity_kg - reserved_kg >= $1
		ORDER BY (lat - $2) ^ 2 + (lng - $3) ^ 2 LIMIT 1 FOR UPDATE`, kg, lat, lng).Scan(&whID, &whName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			conflict(w, "no cold room has enough free capacity")
			return
		}
		fail(w, err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE warehouses SET reserved_kg = reserved_kg + $2 WHERE id = $1::uuid`, whID, kg); err != nil {
		fail(w, err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE lots SET stored_in = $2::uuid,
		expires_at = now() + (expires_at - now()) * 2.5 WHERE id = $1::uuid`, r.PathValue("id"), whID); err != nil {
		fail(w, err)
		return
	}
	if err := emit(ctx, tx, "storage.reserved", map[string]any{
		"lot_id": r.PathValue("id"), "crop": crop, "kg": kg, "warehouse": whName,
	}); err != nil {
		fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"warehouse": whName})
}

// ---------- orders ----------

type OrderInput struct {
	BuyerName     string  `json:"buyer_name"`
	BuyerPhone    string  `json:"buyer_phone"`
	Crop          string  `json:"crop"`
	QuantityKg    float64 `json:"quantity_kg"`
	MaxPricePerKg float64 `json:"max_price_per_kg"`
	MinGrade      string  `json:"min_grade"`
	Lat           float64 `json:"lat"`
	Lng           float64 `json:"lng"`
	NeededInHours float64 `json:"needed_in_hours"`
}

func (a *App) postOrder(w http.ResponseWriter, r *http.Request) {
	var in OrderInput
	if err := readJSON(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.BuyerPhone == "" || in.Crop == "" || in.QuantityKg <= 0 || in.MaxPricePerKg <= 0 {
		fail(w, badInput("buyer_phone, crop, quantity_kg and max_price_per_kg are required"))
		return
	}
	var registeredPhone string
	if err := a.db.QueryRow(r.Context(), `SELECT phone FROM users WHERE id=$1::uuid`, currentClaims(r).UserID).Scan(&registeredPhone); err != nil {
		fail(w, err); return
	}
	accountPhone, phoneErr := normalizeKEPhone(registeredPhone)
	requestPhone, requestErr := normalizeKEPhone(in.BuyerPhone)
	if phoneErr != nil || requestErr != nil || accountPhone != requestPhone {
		fail(w, badInput("the buyer phone used for M-Pesa must match the phone on the signed-in account"))
		return
	}
	in.BuyerPhone = accountPhone
	if in.MinGrade == "" {
		in.MinGrade = "B"
	}
	if !validGrade(in.MinGrade) {
		fail(w, badInput("min_grade must be A, B or C"))
		return
	}
	if in.NeededInHours <= 0 {
		in.NeededInHours = 48
	}
	if in.BuyerName == "" {
		in.BuyerName = in.BuyerPhone
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM crops WHERE name = $1)`, in.Crop).Scan(&exists); err != nil || !exists {
		fail(w, badInput("unknown crop"))
		return
	}
	var buyerID, orderID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO buyers(name, phone, lat, lng, user_id) VALUES ($1, $2, $3, $4, $5::uuid)
		ON CONFLICT (phone) DO UPDATE SET name = EXCLUDED.name, lat = EXCLUDED.lat, lng = EXCLUDED.lng
		WHERE buyers.user_id = EXCLUDED.user_id
		RETURNING id::text`, in.BuyerName, in.BuyerPhone, in.Lat, in.Lng, currentClaims(r).UserID).Scan(&buyerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) { fail(w, badInput("that buyer phone is already linked to another or unverified profile")); return }
		fail(w, err)
		return
	}
	needed := time.Now().Add(time.Duration(in.NeededInHours * float64(time.Hour)))
	if err := tx.QueryRow(ctx, `
		INSERT INTO orders(buyer_id, crop, quantity_kg, remaining_kg, max_price_per_kg, min_grade, lat, lng, needed_by)
		VALUES ($1::uuid, $2, $3, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
		buyerID, in.Crop, in.QuantityKg, in.MaxPricePerKg, in.MinGrade, in.Lat, in.Lng, needed).Scan(&orderID); err != nil {
		fail(w, err)
		return
	}
	if err := emit(ctx, tx, "order.placed", map[string]any{
		"order_id": orderID, "crop": in.Crop, "kg": in.QuantityKg, "buyer": in.BuyerName,
	}); err != nil {
		fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": orderID})
}

// ---------- match lifecycle: proposed -> accepted -> picked_up -> delivered ----------

// acceptMatch: the transporter commits, the buyer's payment is held in escrow.
func (a *App) acceptMatch(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var qty, price float64
	err = tx.QueryRow(ctx, `UPDATE matches SET status = 'accepted', updated_at = now()
		WHERE id = $1::uuid AND status = 'proposed' AND transporter_id IS NOT NULL
		  AND ($3 = 'admin' OR transporter_id = (SELECT id FROM transporters WHERE user_id = $2::uuid))
		RETURNING quantity_kg, price_per_kg`, id, currentClaims(r).UserID, currentClaims(r).Role).Scan(&qty, &price)
	if errors.Is(err, pgx.ErrNoRows) {
		conflict(w, "match is not awaiting acceptance, or no vehicle is assigned yet")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	amount := math.Round(qty * price)
	if err := a.pay.Hold(ctx, id, amount); err != nil {
		fail(w, err)
		return
	}
	escrowStatus := "held"
	paymentEvent := "payment.held"
	if _, ok := a.pay.(*darajaPayments); ok { escrowStatus = "pending"; paymentEvent = "payment.prompted" }
	if _, err := tx.Exec(ctx, `INSERT INTO escrow(match_id, amount_kes, status) VALUES ($1::uuid, $2, $3)`, id, amount, escrowStatus); err != nil {
		fail(w, err)
		return
	}
	if err := emit(ctx, tx, "match.accepted", map[string]any{"match_id": id, "kg": qty}); err != nil {
		fail(w, err)
		return
	}
	if err := emit(ctx, tx, paymentEvent, map[string]any{"match_id": id, "amount_kes": amount}); err != nil {
		fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, err)
		return
	}
	responseStatus := "accepted"
	if escrowStatus == "pending" { responseStatus = "awaiting_payment" }
	writeJSON(w, http.StatusOK, map[string]any{"status": responseStatus, "escrow_kes": amount})
}

func (a *App) pickupMatch(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var lotID string
	var qty float64
	var escrowReady bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM escrow WHERE match_id=$1::uuid AND status='held')`, id).Scan(&escrowReady); err != nil { fail(w, err); return }
	if !escrowReady { conflict(w, "buyer payment has not been confirmed by M-Pesa yet"); return }
	err = tx.QueryRow(ctx, `UPDATE matches SET status = 'picked_up', updated_at = now()
		WHERE id = $1::uuid AND status = 'accepted'
		  AND ($3 = 'admin' OR transporter_id = (SELECT id FROM transporters WHERE user_id = $2::uuid))
		RETURNING lot_id::text, quantity_kg`, id, currentClaims(r).UserID, currentClaims(r).Role).Scan(&lotID, &qty)
	if errors.Is(err, pgx.ErrNoRows) {
		conflict(w, "match must be accepted before pickup")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE lots SET status = 'in_transit' WHERE id = $1::uuid AND remaining_kg = 0`, lotID); err != nil {
		fail(w, err)
		return
	}
	if err := emit(ctx, tx, "pickup.completed", map[string]any{"match_id": id, "kg": qty}); err != nil {
		fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "picked_up"})
}

// deliverMatch: buyer confirms receipt, escrow is released, vehicle is freed at the drop-off point.
func (a *App) deliverMatch(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var lotID, orderID, transporterID string
	var qty float64
	err = tx.QueryRow(ctx, `UPDATE matches m SET status = 'delivered', updated_at = now()
		FROM orders o WHERE m.id = $1::uuid AND m.order_id = o.id AND m.status = 'picked_up'
		  AND ($3 = 'admin' OR o.buyer_id = (SELECT id FROM buyers WHERE user_id = $2::uuid))
		RETURNING m.lot_id::text, m.order_id::text, COALESCE(m.transporter_id::text, ''), m.quantity_kg`, id, currentClaims(r).UserID, currentClaims(r).Role).
		Scan(&lotID, &orderID, &transporterID, &qty)
	if errors.Is(err, pgx.ErrNoRows) {
		conflict(w, "match must be picked up before delivery")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	var amount float64
	if err := tx.QueryRow(ctx, `SELECT amount_kes FROM escrow WHERE match_id=$1::uuid AND status='held' FOR UPDATE`, id).Scan(&amount); err != nil {
		fail(w, err)
		return
	}
	escrowStatus := "released"
	payoutErr := a.pay.Release(ctx, id, amount)
	if errors.Is(payoutErr, ErrPayoutPending) { escrowStatus = "payout_pending" } else if payoutErr != nil { fail(w, payoutErr); return }
	if _, err := tx.Exec(ctx, `UPDATE escrow SET status=$2, settled_at=now() WHERE match_id=$1::uuid AND status='held'`, id, escrowStatus); err != nil { fail(w, err); return }
	stmts := []struct {
		sql  string
		args []any
	}{
		{`UPDATE orders SET filled_kg = filled_kg + $2,
			status = CASE WHEN filled_kg + $2 >= quantity_kg - 0.5 THEN 'fulfilled' ELSE status END
			WHERE id = $1::uuid`, []any{orderID, qty}},
		{`UPDATE lots SET status = 'delivered' WHERE id = $1::uuid AND remaining_kg = 0
			AND NOT EXISTS (SELECT 1 FROM matches WHERE lot_id = $1::uuid AND status IN ('proposed','accepted','picked_up'))`, []any{lotID}},
		{`UPDATE transporters t SET available = true, lat = o.lat, lng = o.lng
			FROM orders o WHERE t.id = NULLIF($1, '')::uuid AND o.id = $2::uuid`, []any{transporterID, orderID}},
	}
	for _, s := range stmts {
		if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
			fail(w, err)
			return
		}
	}
	if err := emit(ctx, tx, "delivery.confirmed", map[string]any{"match_id": id, "kg": qty}); err != nil {
		fail(w, err)
		return
	}
	paymentEvent := "payment.released"
	if escrowStatus == "payout_pending" { paymentEvent = "payment.payout_pending" }
	if err := emit(ctx, tx, paymentEvent, map[string]any{"match_id": id, "amount_kes": amount}); err != nil {
		fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "delivered", "payout_status": escrowStatus, "amount_kes": amount})
}

// declineMatch compensates: quantities return to the lot and order, escrow is refunded, vehicle freed.
func (a *App) declineMatch(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var lotID, orderID, transporterID string
	var qty float64
	err = tx.QueryRow(ctx, `UPDATE matches m SET status = 'cancelled', updated_at = now()
		FROM lots l, orders o WHERE m.id = $1::uuid AND m.lot_id = l.id AND m.order_id = o.id
		  AND m.status IN ('proposed','accepted')
		  AND ($3 = 'admin' OR o.buyer_id = (SELECT id FROM buyers WHERE user_id = $2::uuid)
		       OR m.transporter_id = (SELECT id FROM transporters WHERE user_id = $2::uuid))
		RETURNING m.lot_id::text, m.order_id::text, COALESCE(m.transporter_id::text, ''), m.quantity_kg`, id, currentClaims(r).UserID, currentClaims(r).Role).
		Scan(&lotID, &orderID, &transporterID, &qty)
	if errors.Is(err, pgx.ErrNoRows) {
		conflict(w, "only proposed or accepted matches can be declined")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	var refund float64
	err = tx.QueryRow(ctx, `SELECT amount_kes FROM escrow WHERE match_id=$1::uuid AND status='held' FOR UPDATE`, id).Scan(&refund)
	if err == nil {
		refundStatus := "refunded"
		refundErr := a.pay.Refund(ctx, id, refund)
		if errors.Is(refundErr, ErrPayoutPending) { refundStatus = "refund_pending" } else if refundErr != nil { fail(w, refundErr); return }
		if _, err := tx.Exec(ctx, `UPDATE escrow SET status=$2, settled_at=now() WHERE match_id=$1::uuid AND status='held'`, id, refundStatus); err != nil { fail(w, err); return }
		event := "payment.refunded"; if refundStatus == "refund_pending" { event = "payment.refund_pending" }
		if err := emit(ctx, tx, event, map[string]any{"match_id": id, "amount_kes": refund}); err != nil { fail(w, err); return }
	} else if !errors.Is(err, pgx.ErrNoRows) { fail(w, err); return }
	if _, err := tx.Exec(ctx, `UPDATE escrow SET status='cancelled' WHERE match_id=$1::uuid AND status='pending'`, id); err != nil { fail(w, err); return }
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE lots SET remaining_kg = remaining_kg + $2, status = 'open'
			WHERE id = $1::uuid AND status IN ('open','matched')`, []any{lotID, qty}},
		{`UPDATE orders SET remaining_kg = remaining_kg + $2, status = 'open'
			WHERE id = $1::uuid AND status IN ('open','matched')`, []any{orderID, qty}},
		{`UPDATE transporters SET available = true WHERE id = NULLIF($1, '')::uuid`, []any{transporterID}},
	} {
		if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
			fail(w, err)
			return
		}
	}
	if err := emit(ctx, tx, "match.cancelled", map[string]any{"match_id": id, "kg": qty}); err != nil {
		fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

// ---------- fleet ----------

type TransporterInput struct {
	Name       string  `json:"name"`
	Phone      string  `json:"phone"`
	Vehicle    string  `json:"vehicle"`
	CapacityKg float64 `json:"capacity_kg"`
	Lat        float64 `json:"lat"`
	Lng        float64 `json:"lng"`
}

const geoKey = "geo:transporters"

func (a *App) postTransporter(w http.ResponseWriter, r *http.Request) {
	var in TransporterInput
	if err := readJSON(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.Name == "" || in.Phone == "" || in.CapacityKg <= 0 {
		fail(w, badInput("name, phone and a positive capacity_kg are required"))
		return
	}
	if in.Vehicle == "" {
		in.Vehicle = "Pickup"
	}
	var id string
	err := a.db.QueryRow(r.Context(), `
		INSERT INTO transporters(name, phone, vehicle, capacity_kg, lat, lng, user_id) VALUES ($1,$2,$3,$4,$5,$6,$7::uuid)
		ON CONFLICT (phone) DO UPDATE SET name = EXCLUDED.name, vehicle = EXCLUDED.vehicle,
		  capacity_kg = EXCLUDED.capacity_kg, lat = EXCLUDED.lat, lng = EXCLUDED.lng
		WHERE transporters.user_id = EXCLUDED.user_id
		RETURNING id::text`, in.Name, in.Phone, in.Vehicle, in.CapacityKg, in.Lat, in.Lng, currentClaims(r).UserID).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) { conflict(w, "that transporter phone is already linked to another or unverified profile"); return }
		fail(w, err)
		return
	}
	a.rdb.GeoAdd(r.Context(), geoKey, &redis.GeoLocation{Name: id, Longitude: in.Lng, Latitude: in.Lat})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// postLocation is the transporter app's GPS ping. Redis holds the hot geo-index; Postgres keeps the last fix.
func (a *App) postLocation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Lat float64 `json:"lat"`
		Lng float64 `json:"lng"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, err)
		return
	}
	tag, err := a.db.Exec(r.Context(), `UPDATE transporters SET lat = $2, lng = $3 WHERE id = $1::uuid
		AND ($4 = 'admin' OR user_id = $5::uuid)`,
		r.PathValue("id"), in.Lat, in.Lng, currentClaims(r).Role, currentClaims(r).UserID)
	if err != nil {
		fail(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, pgx.ErrNoRows)
		return
	}
	a.rdb.GeoAdd(r.Context(), geoKey, &redis.GeoLocation{Name: r.PathValue("id"), Longitude: in.Lng, Latitude: in.Lat})
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) nearbyTransporters(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lat, e1 := strconv.ParseFloat(q.Get("lat"), 64)
	lng, e2 := strconv.ParseFloat(q.Get("lng"), 64)
	if e1 != nil || e2 != nil {
		fail(w, badInput("lat and lng are required"))
		return
	}
	radius, err := strconv.ParseFloat(q.Get("radius_km"), 64)
	if err != nil || radius <= 0 {
		radius = 50
	}
	res, err := a.rdb.GeoSearchLocation(r.Context(), geoKey, &redis.GeoSearchLocationQuery{
		GeoSearchQuery: redis.GeoSearchQuery{Longitude: lng, Latitude: lat, Radius: radius, RadiusUnit: "km", Sort: "ASC", Count: 10},
		WithDist:       true,
	}).Result()
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]map[string]any, 0, len(res))
	for _, l := range res {
		out = append(out, map[string]any{"id": l.Name, "distance_km": l.Dist})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) warmGeoIndex(ctx context.Context) {
	rows, err := a.db.Query(ctx, `SELECT id::text, lat, lng FROM transporters`)
	if err != nil {
		return
	}
	defer rows.Close()
	var locs []*redis.GeoLocation
	for rows.Next() {
		var id string
		var lat, lng float64
		if rows.Scan(&id, &lat, &lng) == nil {
			locs = append(locs, &redis.GeoLocation{Name: id, Latitude: lat, Longitude: lng})
		}
	}
	if len(locs) > 0 {
		a.rdb.GeoAdd(ctx, geoKey, locs...)
	}
}

// ---------- stats (cached in Redis for a few seconds) ----------

func (a *App) listPayments(w http.ResponseWriter,r *http.Request) {
	claims:=currentClaims(r)
	rows,err:=a.db.Query(r.Context(),`
		SELECT p.match_id::text,p.amount_kes,p.status,p.mpesa_receipt,p.result_description,p.created_at,e.status
		FROM payment_transactions p
		JOIN matches m ON m.id=p.match_id
		JOIN orders o ON o.id=m.order_id
		JOIN buyers b ON b.id=o.buyer_id
		LEFT JOIN escrow e ON e.match_id=m.id
		WHERE ($2='admin' OR b.user_id=$1::uuid)
		ORDER BY p.created_at DESC LIMIT 100`,claims.UserID,claims.Role)
	if err!=nil{fail(w,err);return}
	defer rows.Close()
	out:=make([]map[string]any,0)
	for rows.Next(){
		var matchID,status string
		var description,escrowStatus,receipt *string
		var amount int64
		var created time.Time
		if err:=rows.Scan(&matchID,&amount,&status,&receipt,&description,&created,&escrowStatus);err!=nil{fail(w,err);return}
		out=append(out,map[string]any{"match_id":matchID,"amount_kes":amount,"payment_status":status,"receipt":receipt,"description":description,"created_at":created,"escrow_status":escrowStatus})
	}
	if err:=rows.Err();err!=nil{fail(w,err);return}
	writeJSON(w,http.StatusOK,out)
}

func (a *App) stats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if cached, err := a.rdb.Get(ctx, "cache:stats").Bytes(); err == nil {
		w.Header().Set("Content-Type", "application/json")
		w.Write(cached)
		return
	}
	rows, err := a.queryJSON(ctx, `SELECT
		(SELECT COALESCE(SUM(remaining_kg), 0) FROM lots WHERE status = 'open')::float8 AS open_kg,
		(SELECT COALESCE(SUM(quantity_kg), 0) FROM matches WHERE status = 'delivered')::float8 AS delivered_kg,
		(SELECT COALESCE(SUM(remaining_kg), 0) FROM lots WHERE status = 'spoiled')::float8 AS spoiled_kg,
		(SELECT COUNT(*) FROM lots WHERE status = 'open' AND risk >= 0.7)::int AS lots_at_risk,
		(SELECT COALESCE(SUM(amount_kes), 0) FROM escrow WHERE status = 'held')::float8 AS escrow_held_kes,
		(SELECT COALESCE(SUM(amount_kes), 0) FROM escrow WHERE status = 'released')::float8 AS paid_out_kes,
		(SELECT COUNT(*) FROM transporters WHERE available)::int AS vehicles_free`)
	if err != nil {
		fail(w, err)
		return
	}
	b, _ := json.Marshal(rows[0])
	a.rdb.Set(ctx, "cache:stats", b, 3*time.Second)
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}
