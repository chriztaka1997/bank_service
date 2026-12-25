// Package memory is an in-memory implementation of repository.Repository.
// Data lives only as long as the process.
package memory

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/chriztaka1997/bank_service/domain"
)

// ErrBalanceMismatch means a change's BalanceAfter doesn't follow from the current balance,
// e.g. because a caller wrote without holding the account lock.
var ErrBalanceMismatch = errors.New("memory: entry balance does not follow current balance")

// Store keeps all data behind one RWMutex, so each Commit is atomic to readers.
type Store struct {
	locker

	mu       sync.RWMutex
	accounts map[string]domain.Account
	txs      []domain.Transaction
	ledger   map[string][]domain.LedgerEntry // accountID -> entries, oldest first
	idem     map[string]domain.IdempotencyRecord
	seq      int64
}

func New() *Store {
	return &Store{
		locker:   newLocker(),
		accounts: map[string]domain.Account{},
		ledger:   map[string][]domain.LedgerEntry{},
		idem:     map[string]domain.IdempotencyRecord{},
	}
}

func (s *Store) GetAccount(ctx context.Context, id string) (domain.Account, error) {
	if err := ctx.Err(); err != nil {
		return domain.Account{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrAccountNotFound
	}
	return acc, nil
}

func (s *Store) ListLedgerEntries(ctx context.Context, accountID string) ([]domain.LedgerEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.accounts[accountID]; !ok {
		return nil, domain.ErrAccountNotFound
	}
	return slices.Clone(s.ledger[accountID]), nil
}

func (s *Store) GetIdempotency(ctx context.Context, key string) (domain.IdempotencyRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.IdempotencyRecord{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.idem[key]
	if !ok {
		return domain.IdempotencyRecord{}, false, nil
	}
	return cloneRecord(rec), true, nil
}

// Commit checks the whole change first and only then applies it, so a failed
// change leaves no partial state. The checks mirror DB CHECK/UNIQUE constraints.
func (s *Store) Commit(ctx context.Context, c domain.Change) (domain.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return domain.Receipt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	balances := map[string]int64{}
	if c.NewAccount != nil {
		if _, ok := s.accounts[c.NewAccount.ID]; ok {
			return domain.Receipt{}, domain.ErrAccountExists
		}
		balances[c.NewAccount.ID] = 0
	}
	for _, e := range c.Entries {
		bal, ok := balances[e.AccountID]
		if !ok {
			acc, exists := s.accounts[e.AccountID]
			if !exists {
				return domain.Receipt{}, domain.ErrAccountNotFound
			}
			bal = acc.Balance
		}
		if e.BalanceAfter != bal+e.Amount {
			return domain.Receipt{}, ErrBalanceMismatch
		}
		if e.BalanceAfter < 0 {
			return domain.Receipt{}, domain.ErrInsufficientFunds
		}
		balances[e.AccountID] = e.BalanceAfter
	}
	key := c.Transaction.IdempotencyKey
	if key != "" {
		if _, ok := s.idem[key]; ok {
			return domain.Receipt{}, domain.ErrIdempotencyConflict
		}
	}

	if c.NewAccount != nil {
		s.accounts[c.NewAccount.ID] = *c.NewAccount
	}
	entries := slices.Clone(c.Entries)
	for i := range entries {
		s.seq++
		entries[i].ID = s.seq
		acc := s.accounts[entries[i].AccountID]
		acc.Balance = entries[i].BalanceAfter
		acc.UpdatedAt = c.Transaction.CreatedAt
		s.accounts[acc.ID] = acc
		s.ledger[acc.ID] = append(s.ledger[acc.ID], entries[i])
	}
	s.txs = append(s.txs, c.Transaction)

	receipt := domain.Receipt{Transaction: c.Transaction, Entries: entries}
	if key != "" {
		rec := domain.IdempotencyRecord{Key: key, Fingerprint: c.Fingerprint, Receipt: receipt}
		if c.NewAccount != nil {
			acc := s.accounts[c.NewAccount.ID]
			rec.Account = &acc
		}
		s.idem[key] = cloneRecord(rec)
	}
	return receipt, nil
}

func cloneRecord(rec domain.IdempotencyRecord) domain.IdempotencyRecord {
	rec.Receipt.Entries = slices.Clone(rec.Receipt.Entries)
	if rec.Account != nil {
		acc := *rec.Account
		rec.Account = &acc
	}
	return rec
}
