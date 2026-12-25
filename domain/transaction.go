package domain

import "time"

// TxType is the kind of business operation a Transaction records.
type TxType string

const (
	TxOpen       TxType = "OPEN"
	TxDeposit    TxType = "DEPOSIT"
	TxWithdrawal TxType = "WITHDRAWAL"
	TxTransfer   TxType = "TRANSFER"
)

// Transaction records one business operation ("what happened").
type Transaction struct {
	ID             string
	Type           TxType
	Amount         int64  // always > 0
	FromAccountID  string // "" for OPEN and DEPOSIT
	ToAccountID    string // "" for WITHDRAWAL
	IdempotencyKey string
	CreatedAt      time.Time
}

// LedgerEntry records how one account's balance moved ("how it happened").
// Entries are append-only: they are never updated or deleted.
type LedgerEntry struct {
	ID            int64 // increasing sequence, set by the repository
	TransactionID string
	AccountID     string
	Amount        int64 // signed: +credit / -debit
	BalanceAfter  int64
	CreatedAt     time.Time
}

// Receipt is the result of every write, and what an idempotent replay returns.
type Receipt struct {
	Transaction Transaction
	Entries     []LedgerEntry
}

// BalanceOf returns the balance of accountID right after this operation.
func (r Receipt) BalanceOf(accountID string) (int64, bool) {
	for _, e := range r.Entries {
		if e.AccountID == accountID {
			return e.BalanceAfter, true
		}
	}
	return 0, false
}

// IdempotencyRecord is the stored result of a write made with an idempotency key.
type IdempotencyRecord struct {
	Key         string
	Fingerprint string
	Account     *Account // set for CreateAccount only
	Receipt     Receipt
}

// Change is one atomic write to the repository.
// Each entry's BalanceAfter is the single source of the account's new balance.
type Change struct {
	NewAccount  *Account // CreateAccount only
	Transaction Transaction
	Entries     []LedgerEntry // IDs are assigned by the repository
	Fingerprint string        // stored with Transaction.IdempotencyKey when the key is non-empty
}
