package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chriztaka1997/bank_service/domain"
)

func openChange(id string, amount int64, key string) domain.Change {
	tx := domain.Transaction{ID: "tx-" + id, Type: domain.TxOpen, Amount: amount, ToAccountID: id, IdempotencyKey: key, CreatedAt: time.Now()}
	return domain.Change{
		NewAccount:  &domain.Account{ID: id, OwnerName: "owner"},
		Transaction: tx,
		Entries:     []domain.LedgerEntry{{TransactionID: tx.ID, AccountID: id, Amount: amount, BalanceAfter: amount}},
		Fingerprint: "fp",
	}
}

func TestCommitRejectsInvalidChangeWithoutPartialState(t *testing.T) {
	ctx := context.Background()
	s := New()
	if _, err := s.Commit(ctx, openChange("A", 100, "")); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		c    domain.Change
		want error
	}{
		{"duplicate account", openChange("A", 5, ""), domain.ErrAccountExists},
		{"unknown account", domain.Change{Entries: []domain.LedgerEntry{{AccountID: "X", Amount: 1, BalanceAfter: 1}}}, domain.ErrAccountNotFound},
		{"negative balance", domain.Change{Entries: []domain.LedgerEntry{{AccountID: "A", Amount: -101, BalanceAfter: -1}}}, domain.ErrInsufficientFunds},
		{"balance mismatch", domain.Change{Entries: []domain.LedgerEntry{{AccountID: "A", Amount: 1, BalanceAfter: 999}}}, ErrBalanceMismatch},
		{"second entry invalid", domain.Change{Entries: []domain.LedgerEntry{
			{AccountID: "A", Amount: 10, BalanceAfter: 110},
			{AccountID: "X", Amount: 1, BalanceAfter: 1},
		}}, domain.ErrAccountNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.Commit(ctx, tt.c); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			acc, _ := s.GetAccount(ctx, "A")
			entries, _ := s.ListLedgerEntries(ctx, "A")
			if acc.Balance != 100 || len(entries) != 1 {
				t.Fatalf("state changed: balance=%d entries=%d", acc.Balance, len(entries))
			}
		})
	}
}

func TestCommitAssignsIncreasingIDsAndStoresFinalReceipt(t *testing.T) {
	ctx := context.Background()
	s := New()
	r1, _ := s.Commit(ctx, openChange("A", 100, "k1"))
	r2, _ := s.Commit(ctx, openChange("B", 100, "k2"))
	if r1.Entries[0].ID != 1 || r2.Entries[0].ID != 2 {
		t.Fatalf("ids = %d, %d", r1.Entries[0].ID, r2.Entries[0].ID)
	}
	rec, ok, _ := s.GetIdempotency(ctx, "k1")
	if !ok || rec.Receipt.Entries[0].ID != 1 || rec.Account == nil || rec.Account.Balance != 100 {
		t.Fatalf("stored record = %+v", rec)
	}
	if _, err := s.Commit(ctx, openChange("C", 1, "k1")); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("reused key: err = %v", err)
	}
}

func TestReturnedDataIsACopy(t *testing.T) {
	ctx := context.Background()
	s := New()
	r, _ := s.Commit(ctx, openChange("A", 100, "k"))
	r.Entries[0].Amount = 0

	entries, _ := s.ListLedgerEntries(ctx, "A")
	entries[0].Amount = 0
	rec, _, _ := s.GetIdempotency(ctx, "k")
	rec.Receipt.Entries[0].Amount = 0
	rec.Account.Balance = 0

	entries, _ = s.ListLedgerEntries(ctx, "A")
	rec, _, _ = s.GetIdempotency(ctx, "k")
	if entries[0].Amount != 100 || rec.Receipt.Entries[0].Amount != 100 || rec.Account.Balance != 100 {
		t.Fatal("stored data was changed through a returned value")
	}
}

func TestLockKeyInFlightSet(t *testing.T) {
	s := New()
	unlock, err := s.LockKey("k")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LockKey("k"); !errors.Is(err, domain.ErrRequestInProgress) {
		t.Fatalf("second lock: err = %v", err)
	}
	unlock()
	if len(s.inflight) != 0 {
		t.Fatalf("key leaked: %v", s.inflight)
	}
	unlock2, err := s.LockKey("k")
	if err != nil {
		t.Fatalf("relock after release: %v", err)
	}
	unlock2()
	if _, err := s.LockKey(""); err != nil {
		t.Fatalf("empty key: %v", err)
	}
}
