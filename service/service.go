// Package service holds the banking business rules. It validates input, takes the
// repository's central locks, checks idempotency and commits each operation atomically.
package service

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/chriztaka1997/bank_service/domain"
	"github.com/chriztaka1997/bank_service/repository"
)

type Service struct {
	repo repository.Repository
	now  func() time.Time
}

type Option func(*Service)

// WithClock overrides the clock used for timestamps (useful in tests).
func WithClock(f func() time.Time) Option { return func(s *Service) { s.now = f } }

func New(repo repository.Repository, opts ...Option) *Service {
	s := &Service{repo: repo, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	return s
}

// CreateAccount opens an account with an initial deposit greater than zero.
func (s *Service) CreateAccount(ctx context.Context, owner string, initialDeposit int64, key string) (domain.Account, domain.Receipt, error) {
	owner = strings.TrimSpace(owner)
	if err := ctx.Err(); err != nil {
		return domain.Account{}, domain.Receipt{}, err
	}
	if owner == "" {
		return domain.Account{}, domain.Receipt{}, domain.ErrInvalidOwner
	}
	if err := validateAmount(initialDeposit); err != nil {
		return domain.Account{}, domain.Receipt{}, err
	}

	// The account is new, so only the idempotency key needs a lock.
	unlockKey, err := s.repo.LockKey(key)
	if err != nil {
		return domain.Account{}, domain.Receipt{}, err
	}
	defer unlockKey()

	fp := fingerprint(domain.TxOpen, "", "", initialDeposit, owner)
	if rec, ok, err := s.checkIdem(ctx, key, fp); err != nil || ok {
		if err != nil {
			return domain.Account{}, domain.Receipt{}, err
		}
		return *rec.Account, rec.Receipt, nil
	}

	now := s.now()
	acc := domain.Account{ID: newID(), OwnerName: owner, CreatedAt: now, UpdatedAt: now}
	tx := s.newTx(domain.TxOpen, initialDeposit, "", acc.ID, key, now)
	receipt, err := s.repo.Commit(ctx, domain.Change{
		NewAccount:  &acc,
		Transaction: tx,
		Entries:     []domain.LedgerEntry{entry(tx, acc.ID, initialDeposit, initialDeposit)},
		Fingerprint: fp,
	})
	if err != nil {
		return domain.Account{}, domain.Receipt{}, internal(err)
	}
	acc.Balance = initialDeposit
	return acc, receipt, nil
}

// Deposit adds amount to the account.
func (s *Service) Deposit(ctx context.Context, accountID string, amount int64, key string) (domain.Receipt, error) {
	return s.write(ctx, accountID, "", domain.TxDeposit, amount, key)
}

// Withdraw removes amount from the account. Overdrafts are rejected.
func (s *Service) Withdraw(ctx context.Context, accountID string, amount int64, key string) (domain.Receipt, error) {
	return s.write(ctx, accountID, "", domain.TxWithdrawal, amount, key)
}

// Transfer moves amount from one account to another.
func (s *Service) Transfer(ctx context.Context, fromID, toID string, amount int64, key string) (domain.Receipt, error) {
	if fromID == toID {
		return domain.Receipt{}, domain.ErrSameAccount
	}
	return s.write(ctx, fromID, toID, domain.TxTransfer, amount, key)
}

// Balance returns the latest committed balance. It waits only for in-flight
// writes to the same account; the atomic Commit alone already makes the read consistent.
func (s *Service) Balance(ctx context.Context, accountID string) (int64, error) {
	if err := s.mustExist(ctx, accountID); err != nil {
		return 0, err
	}
	defer s.repo.RLockAccount(accountID)()
	acc, err := s.repo.GetAccount(ctx, accountID) // read again under the lock
	if err != nil {
		return 0, err
	}
	return acc.Balance, nil
}

// Statement returns the account's ledger entries, oldest first.
func (s *Service) Statement(ctx context.Context, accountID string) ([]domain.LedgerEntry, error) {
	if err := s.mustExist(ctx, accountID); err != nil {
		return nil, err
	}
	defer s.repo.RLockAccount(accountID)()
	return s.repo.ListLedgerEntries(ctx, accountID)
}

// write runs Deposit, Withdraw and Transfer. For a transfer, a is the source and b the
// destination; otherwise b is "". Lock order is always key first, then accounts sorted by id.
func (s *Service) write(ctx context.Context, a, b string, typ domain.TxType, amount int64, key string) (domain.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return domain.Receipt{}, err
	}
	if err := validateAmount(amount); err != nil {
		return domain.Receipt{}, err
	}
	ids := []string{a}
	if b != "" {
		ids = append(ids, b)
	}
	// Check existence before locking, so unknown ids never create locks.
	for _, id := range ids {
		if err := s.mustExist(ctx, id); err != nil {
			return domain.Receipt{}, err
		}
	}

	unlockKey, err := s.repo.LockKey(key)
	if err != nil {
		return domain.Receipt{}, err
	}
	defer unlockKey()
	defer s.repo.LockAccounts(ids...)()

	fp := fingerprint(typ, a, b, amount, "")
	if rec, ok, err := s.checkIdem(ctx, key, fp); err != nil || ok {
		return rec.Receipt, err
	}

	// Re-read under the lock: this is the latest balance and nobody else can change it now.
	accA, err := s.repo.GetAccount(ctx, a)
	if err != nil {
		return domain.Receipt{}, err
	}
	now := s.now()
	var tx domain.Transaction
	var entries []domain.LedgerEntry
	switch typ {
	case domain.TxDeposit:
		if amount > math.MaxInt64-accA.Balance {
			return domain.Receipt{}, domain.ErrBalanceOverflow
		}
		tx = s.newTx(typ, amount, "", a, key, now)
		entries = []domain.LedgerEntry{entry(tx, a, amount, accA.Balance+amount)}
	case domain.TxWithdrawal:
		if accA.Balance < amount {
			return domain.Receipt{}, domain.ErrInsufficientFunds
		}
		tx = s.newTx(typ, amount, a, "", key, now)
		entries = []domain.LedgerEntry{entry(tx, a, -amount, accA.Balance-amount)}
	case domain.TxTransfer:
		accB, err := s.repo.GetAccount(ctx, b)
		if err != nil {
			return domain.Receipt{}, err
		}
		if accA.Balance < amount {
			return domain.Receipt{}, domain.ErrInsufficientFunds
		}
		if amount > math.MaxInt64-accB.Balance {
			return domain.Receipt{}, domain.ErrBalanceOverflow
		}
		tx = s.newTx(typ, amount, a, b, key, now)
		entries = []domain.LedgerEntry{
			entry(tx, a, -amount, accA.Balance-amount),
			entry(tx, b, amount, accB.Balance+amount),
		}
	}

	// Mutexes can't be cancelled, so check again before doing the work.
	if err := ctx.Err(); err != nil {
		return domain.Receipt{}, err
	}
	receipt, err := s.repo.Commit(ctx, domain.Change{Transaction: tx, Entries: entries, Fingerprint: fp})
	if err != nil {
		return domain.Receipt{}, internal(err)
	}
	return receipt, nil
}

// checkIdem returns the stored record if key was already used with the same parameters.
func (s *Service) checkIdem(ctx context.Context, key, fp string) (domain.IdempotencyRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.IdempotencyRecord{}, false, err
	}
	if key == "" {
		return domain.IdempotencyRecord{}, false, nil
	}
	rec, ok, err := s.repo.GetIdempotency(ctx, key)
	if err != nil || !ok {
		return domain.IdempotencyRecord{}, false, err
	}
	if rec.Fingerprint != fp {
		return domain.IdempotencyRecord{}, false, domain.ErrIdempotencyConflict
	}
	return rec, true, nil
}

func (s *Service) mustExist(ctx context.Context, id string) error {
	_, err := s.repo.GetAccount(ctx, id)
	return err
}

func (s *Service) newTx(typ domain.TxType, amount int64, from, to, key string, now time.Time) domain.Transaction {
	return domain.Transaction{ID: newID(), Type: typ, Amount: amount, FromAccountID: from, ToAccountID: to, IdempotencyKey: key, CreatedAt: now}
}

func entry(tx domain.Transaction, accountID string, amount, balanceAfter int64) domain.LedgerEntry {
	return domain.LedgerEntry{TransactionID: tx.ID, AccountID: accountID, Amount: amount, BalanceAfter: balanceAfter, CreatedAt: tx.CreatedAt}
}

func validateAmount(amount int64) error {
	if amount <= 0 {
		return domain.ErrInvalidAmount
	}
	return nil
}

func fingerprint(typ domain.TxType, from, to string, amount int64, owner string) string {
	return fmt.Sprintf("%s|%s|%s|%d|%s", typ, from, to, amount, owner)
}

// internal wraps a repository rejection the service should have prevented,
// so callers don't mistake it for a business error.
func internal(err error) error {
	return fmt.Errorf("service: internal error: %w", err)
}
