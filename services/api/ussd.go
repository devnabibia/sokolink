package main

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type hub struct {
	Name     string
	Lat, Lng float64
}

// USSD has no GPS, so farmers pick the nearest collection hub.
var hubs = []hub{
	{"Kisumu", -0.0917, 34.7680},
	{"Kakamega", 0.2827, 34.7519},
	{"Eldoret", 0.5143, 35.2698},
	{"Nakuru", -0.3031, 36.0800},
}

var grades = []string{"A", "B", "C"}

// ussd implements an Africa's Talking style callback. The gateway sends the whole
// answer path in `text` ("1*2*300*1*3"), so the menu itself is stateless; Redis holds a
// per-session marker so a retried final step cannot list the same lot twice.
func (a *App) ussd(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	expected := os.Getenv("USSD_CALLBACK_TOKEN")
	provided := r.Header.Get("X-USSD-Token")
	if provided == "" { provided = r.FormValue("token") }
	if len(expected) < 32 || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx := r.Context()
	session, phone, text := r.FormValue("sessionId"), r.FormValue("phoneNumber"), r.FormValue("text")
	reply := func(s string) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte(s))
	}
	var userID string
	if err := a.db.QueryRow(ctx, `SELECT id::text FROM users WHERE phone=$1 AND role='farmer' AND active=true`, phone).Scan(&userID); err != nil {
		reply("END Please register a SokoLink farmer account before using USSD.")
		return
	}
	steps := []string{}
	if text != "" {
		steps = strings.Split(text, "*")
	}

	rows, err := a.queryJSON(ctx, `SELECT name FROM crops ORDER BY name LIMIT 8`)
	if err != nil {
		reply("END Service is busy. Please try again.")
		return
	}
	crops := make([]string, len(rows))
	for i, row := range rows {
		crops[i] = row["name"].(string)
	}
	pick := func(s string, n int) (int, bool) {
		i, err := strconv.Atoi(s)
		return i - 1, err == nil && i >= 1 && i <= n
	}

	switch {
	case len(steps) == 0:
		reply("CON Karibu SokoLink\n1. List produce\n2. My lots")

	case steps[0] == "2":
		lots, err := a.queryJSON(ctx, `
			SELECT l.crop, l.remaining_kg, GREATEST(EXTRACT(EPOCH FROM (l.expires_at - now())) / 3600, 0)::float8 AS hrs
			FROM lots l JOIN farmers f ON f.id = l.farmer_id
			WHERE f.user_id = $1::uuid AND l.status IN ('open','matched','in_transit')
			ORDER BY l.expires_at LIMIT 3`, userID)
		if err != nil || len(lots) == 0 {
			reply("END You have no active lots.")
			return
		}
		var b strings.Builder
		b.WriteString("END Your lots:\n")
		for _, l := range lots {
			fmt.Fprintf(&b, "%s %.0fkg, %.0fh left\n", l["crop"], l["remaining_kg"], l["hrs"])
		}
		reply(b.String())

	case steps[0] != "1":
		reply("END Invalid choice.")

	case len(steps) == 1:
		var b strings.Builder
		b.WriteString("CON Crop:\n")
		for i, c := range crops {
			fmt.Fprintf(&b, "%d. %s\n", i+1, c)
		}
		reply(b.String())

	case len(steps) == 2:
		if _, ok := pick(steps[1], len(crops)); !ok {
			reply("END Invalid crop.")
			return
		}
		reply("CON Quantity in kg:")

	case len(steps) == 3:
		if q, err := strconv.ParseFloat(steps[2], 64); err != nil || q <= 0 {
			reply("END Enter a number of kg, e.g. 250.")
			return
		}
		reply("CON Quality:\n1. A (best)\n2. B\n3. C")

	case len(steps) == 4:
		if _, ok := pick(steps[3], len(grades)); !ok {
			reply("END Invalid quality.")
			return
		}
		var b strings.Builder
		b.WriteString("CON Pickup point:\n")
		for i, h := range hubs {
			fmt.Fprintf(&b, "%d. %s\n", i+1, h.Name)
		}
		reply(b.String())

	default:
		ci, ok1 := pick(steps[1], len(crops))
		gi, ok2 := pick(steps[3], len(grades))
		hi, ok3 := pick(steps[4], len(hubs))
		qty, err := strconv.ParseFloat(steps[2], 64)
		if !ok1 || !ok2 || !ok3 || err != nil || qty <= 0 {
			reply("END Invalid input. Please start again.")
			return
		}
		// Retries of the final step must not create a second lot.
		first, rerr := a.rdb.SetNX(ctx, "ussd:done:"+session, 1, 10*time.Minute).Result()
		if rerr == nil && !first {
			reply("END Your produce is already listed.")
			return
		}
		h := hubs[hi]
		_, err = a.createLot(ctx, userID, LotInput{
			FarmerPhone: phone, Crop: crops[ci], QuantityKg: qty, Grade: grades[gi], Lat: h.Lat, Lng: h.Lng,
		})
		if err != nil {
			a.rdb.Del(ctx, "ussd:done:"+session)
			reply("END Could not list your produce. Please try again.")
			return
		}
		reply(fmt.Sprintf("END Listed %.0fkg %s at %s. We will SMS you when a buyer and truck are found.", qty, crops[ci], h.Name))
	}
}
