package main

import (
	"context"
	"log"
)

// Payments is the settlement boundary. Swap mockPayments for an M-Pesa (Daraja) adapter:
// Hold = STK push collecting from the buyer, Release = B2C payout to the farmer/transporter,
// Refund = reversal. Calls must be idempotent per matchID.
type Payments interface {
	Hold(ctx context.Context, matchID string, amountKES float64) error
	Release(ctx context.Context, matchID string, amountKES float64) error
	Refund(ctx context.Context, matchID string, amountKES float64) error
}

type mockPayments struct{}

func (mockPayments) Hold(_ context.Context, id string, amt float64) error {
	log.Printf("[mock-pay] hold %.0f KES for match %s", amt, id)
	return nil
}
func (mockPayments) Release(_ context.Context, id string, amt float64) error {
	log.Printf("[mock-pay] release %.0f KES for match %s", amt, id)
	return nil
}
func (mockPayments) Refund(_ context.Context, id string, amt float64) error {
	log.Printf("[mock-pay] refund %.0f KES for match %s", amt, id)
	return nil
}
