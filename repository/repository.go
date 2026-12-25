// Package repository defines the storage layer used by the service layer.
package repository

import (
	"context"

	"github.com/chriztaka1997/bank_service/domain"
)

// Locker provides the central locks shared by every Service using the same repository.
// It is the in-memory equivalent of database row locks.
type Locker interface {
	// LockAccounts write-locks the accounts in sorted id order, so concurrent callers can't deadlock.
	LockAccounts(ids ...string) (unlock func())
	// RLockAccount read-locks one account: it waits for in-flight writes to that account only.
	RLockAccount(id string) (unlock func())
	// LockKey marks an idempotency key as in flight, like Redis SET NX. It returns
	// domain.ErrRequestInProgress if the key is already held. An empty key is a no-op.
	LockKey(key string) (unlock func(), err error)
}

// Repository stores accounts, transactions, the ledger and idempotency records.
// Every method returns copies, so callers can't change stored data.
type Repository interface {
	Locker
	GetAccount(ctx context.Context, id string) (domain.Account, error)
	// Commit applies the whole change atomically, or nothing if it is invalid.
	Commit(ctx context.Context, c domain.Change) (domain.Receipt, error)
	GetIdempotency(ctx context.Context, key string) (domain.IdempotencyRecord, bool, error)
	// ListLedgerEntries returns the account's entries, oldest first.
	ListLedgerEntries(ctx context.Context, accountID string) ([]domain.LedgerEntry, error)
}
