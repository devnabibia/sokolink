package main

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
)

// emit writes a domain event to the outbox inside the caller's transaction.
func emit(ctx context.Context, tx pgx.Tx, subject string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbox(subject, payload) VALUES ($1, $2)`, subject, b)
	return err
}

// relayOutbox publishes committed outbox rows to JetStream. The Nats-Msg-Id header lets
// JetStream drop duplicates if a crash happens between publish and marking the row.
func (a *App) relayOutbox(ctx context.Context) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := a.relayBatch(ctx); err != nil {
				log.Printf("outbox relay: %v", err)
			}
		}
	}
}

func (a *App) relayBatch(ctx context.Context) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `SELECT id, subject, payload FROM outbox
		WHERE NOT published ORDER BY id LIMIT 100 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}
	type row struct {
		id      int64
		subject string
		payload []byte
	}
	var batch []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.subject, &r.payload); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, r)
	}
	rows.Close()
	if len(batch) == 0 {
		return nil
	}

	for _, r := range batch {
		msg := nats.NewMsg(r.subject)
		msg.Data = r.payload
		msg.Header.Set("Nats-Msg-Id", "outbox-"+strconv.FormatInt(r.id, 10))
		msg.Header.Set("Outbox-Id", strconv.FormatInt(r.id, 10))
		if _, err := a.js.PublishMsg(msg); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE outbox SET published = true WHERE id = $1`, r.id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// eventSubjects must match the stream's subjects in main.go.
var eventSubjects = []string{"lot", "order", "match", "delivery", "storage", "payment", "pickup"}

// consumeEvents appends every event to the audit log that feeds the dashboard activity feed.
// One durable consumer per subject family, because a consumer filter must sit inside the stream's subjects.
func (a *App) consumeEvents(ctx context.Context) error {
	handler := func(m *nats.Msg) {
		id, err := strconv.ParseInt(m.Header.Get("Outbox-Id"), 10, 64)
		if err != nil {
			m.Term()
			return
		}
		_, err = a.db.Exec(ctx, `INSERT INTO events(outbox_id, subject, payload) VALUES ($1, $2, $3)
			ON CONFLICT (outbox_id) DO NOTHING`, id, m.Subject, m.Data)
		if err != nil {
			log.Printf("event log: %v", err)
			m.Nak()
			return
		}
		m.Ack()
	}
	for _, family := range eventSubjects {
		if _, err := a.js.Subscribe(family+".>", handler,
			nats.Durable("event-log-"+family), nats.ManualAck(), nats.AckWait(15*time.Second)); err != nil {
			return err
		}
	}
	return nil
}
