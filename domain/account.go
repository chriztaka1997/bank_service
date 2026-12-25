// Package domain holds the types and errors shared by the service and repository layers.
package domain

import "time"

// Account is a bank account. Balance is in minor units (e.g. cents) and is never negative.
type Account struct {
	ID        string
	OwnerName string
	Balance   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}
