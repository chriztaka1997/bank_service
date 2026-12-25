package service

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/chriztaka1997/bank_service/domain"
	"github.com/chriztaka1997/bank_service/repository/memory"
)

func newTestService(t *testing.T) (*Service, *memory.Store) {
	t.Helper()
	store := memory.New()
	return New(store), store
}

func mustOpen(t *testing.T, s *Service, amount int64) string {
	t.Helper()
	acc, _, err := s.CreateAccount(context.Background(), "owner", amount, "")
	if err != nil {
		t.Fatal(err)
	}
	return acc.ID
}

func balance(t *testing.T, s *Service, id string) int64 {
	t.Helper()
	b, err := s.Balance(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ledgerLen(t *testing.T, s *Service, id string) int {
	t.Helper()
	entries, err := s.Statement(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestCreateAccount(t *testing.T) {
	tests := []struct {
		name    string
		ctx     context.Context
		owner   string
		deposit int64
		want    error
	}{
		{"ok", context.Background(), "  Alice ", 100, nil},
		{"zero deposit", context.Background(), "Alice", 0, domain.ErrInvalidAmount},
		{"negative deposit", context.Background(), "Alice", -1, domain.ErrInvalidAmount},
		{"empty owner", context.Background(), "   ", 100, domain.ErrInvalidOwner},
		{"cancelled ctx", cancelled(), "Alice", 100, context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestService(t)
			acc, r, err := s.CreateAccount(tt.ctx, tt.owner, tt.deposit, "")
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if err != nil {
				return
			}
			if acc.OwnerName != "Alice" || acc.Balance != 100 || acc.ID == "" {
				t.Fatalf("account = %+v", acc)
			}
			if r.Transaction.Type != domain.TxOpen || r.Transaction.ToAccountID != acc.ID {
				t.Fatalf("tx = %+v", r.Transaction)
			}
			if b, _ := r.BalanceOf(acc.ID); b != 100 {
				t.Fatalf("receipt balance = %d", b)
			}
			if balance(t, s, acc.ID) != 100 || ledgerLen(t, s, acc.ID) != 1 {
				t.Fatal("stored state wrong")
			}
		})
	}
}

func TestDepositWithdraw(t *testing.T) {
	tests := []struct {
		name        string
		op          func(s *Service, ctx context.Context, id string, amt int64) (domain.Receipt, error)
		ctx         context.Context
		unknown     bool
		amount      int64
		want        error
		wantBalance int64
		wantEntry   int64
	}{
		{"deposit ok", (*Service).depositNoKey, context.Background(), false, 50, nil, 150, 50},
		{"deposit zero", (*Service).depositNoKey, context.Background(), false, 0, domain.ErrInvalidAmount, 100, 0},
		{"deposit unknown", (*Service).depositNoKey, context.Background(), true, 10, domain.ErrAccountNotFound, 100, 0},
		{"deposit overflow", (*Service).depositNoKey, context.Background(), false, math.MaxInt64 - 99, domain.ErrBalanceOverflow, 100, 0},
		{"deposit cancelled", (*Service).depositNoKey, cancelled(), false, 10, context.Canceled, 100, 0},
		{"withdraw ok", (*Service).withdrawNoKey, context.Background(), false, 40, nil, 60, -40},
		{"withdraw all", (*Service).withdrawNoKey, context.Background(), false, 100, nil, 0, -100},
		{"withdraw overdraft", (*Service).withdrawNoKey, context.Background(), false, 101, domain.ErrInsufficientFunds, 100, 0},
		{"withdraw negative", (*Service).withdrawNoKey, context.Background(), false, -5, domain.ErrInvalidAmount, 100, 0},
		{"withdraw unknown", (*Service).withdrawNoKey, context.Background(), true, 10, domain.ErrAccountNotFound, 100, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestService(t)
			id := mustOpen(t, s, 100)
			target := id
			if tt.unknown {
				target = "missing"
			}
			r, err := tt.op(s, tt.ctx, target, tt.amount)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if got := balance(t, s, id); got != tt.wantBalance {
				t.Fatalf("balance = %d, want %d", got, tt.wantBalance)
			}
			if err != nil {
				if ledgerLen(t, s, id) != 1 {
					t.Fatal("rejected op wrote a ledger entry")
				}
				return
			}
			if len(r.Entries) != 1 || r.Entries[0].Amount != tt.wantEntry || r.Entries[0].BalanceAfter != tt.wantBalance {
				t.Fatalf("entries = %+v", r.Entries)
			}
		})
	}
}

func (s *Service) depositNoKey(ctx context.Context, id string, amt int64) (domain.Receipt, error) {
	return s.Deposit(ctx, id, amt, "")
}

func (s *Service) withdrawNoKey(ctx context.Context, id string, amt int64) (domain.Receipt, error) {
	return s.Withdraw(ctx, id, amt, "")
}

func TestTransfer(t *testing.T) {
	tests := []struct {
		name         string
		fromBal      int64
		toBal        int64
		amount       int64
		same         bool
		unknownTo    bool
		want         error
		wantA, wantB int64
	}{
		{"ok", 100, 50, 30, false, false, nil, 70, 80},
		{"whole balance", 100, 50, 100, false, false, nil, 0, 150},
		{"overdraft", 100, 50, 101, false, false, domain.ErrInsufficientFunds, 100, 50},
		{"zero", 100, 50, 0, false, false, domain.ErrInvalidAmount, 100, 50},
		{"same account", 100, 50, 10, true, false, domain.ErrSameAccount, 100, 50},
		{"unknown destination", 100, 50, 10, false, true, domain.ErrAccountNotFound, 100, 50},
		{"credit overflow", 100, math.MaxInt64 - 5, 10, false, false, domain.ErrBalanceOverflow, 100, math.MaxInt64 - 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestService(t)
			a, b := mustOpen(t, s, tt.fromBal), mustOpen(t, s, tt.toBal)
			to := b
			if tt.same {
				to = a
			}
			if tt.unknownTo {
				to = "missing"
			}
			r, err := s.Transfer(context.Background(), a, to, tt.amount, "")
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if balance(t, s, a) != tt.wantA || balance(t, s, b) != tt.wantB {
				t.Fatalf("balances = %d, %d", balance(t, s, a), balance(t, s, b))
			}
			if err != nil {
				if ledgerLen(t, s, a) != 1 || ledgerLen(t, s, b) != 1 {
					t.Fatal("rejected transfer wrote ledger entries")
				}
				return
			}
			if len(r.Entries) != 2 || r.Entries[0].AccountID != a || r.Entries[0].Amount != -tt.amount ||
				r.Entries[1].AccountID != b || r.Entries[0].Amount+r.Entries[1].Amount != 0 {
				t.Fatalf("entries = %+v", r.Entries)
			}
		})
	}
}

func TestBalanceAndStatementUnknownAccount(t *testing.T) {
	s, _ := newTestService(t)
	if _, err := s.Balance(context.Background(), "missing"); !errors.Is(err, domain.ErrAccountNotFound) {
		t.Fatalf("Balance err = %v", err)
	}
	if _, err := s.Statement(context.Background(), "missing"); !errors.Is(err, domain.ErrAccountNotFound) {
		t.Fatalf("Statement err = %v", err)
	}
}

func TestStatementIsACopy(t *testing.T) {
	s, _ := newTestService(t)
	id := mustOpen(t, s, 100)
	entries, _ := s.Statement(context.Background(), id)
	entries[0].Amount = 0
	entries, _ = s.Statement(context.Background(), id)
	if entries[0].Amount != 100 {
		t.Fatal("statement change leaked into the ledger")
	}
}

func TestIdempotency(t *testing.T) {
	ctx := context.Background()

	t.Run("same key same params replays", func(t *testing.T) {
		s, _ := newTestService(t)
		id := mustOpen(t, s, 100)
		r1, err := s.Deposit(ctx, id, 10, "k")
		if err != nil {
			t.Fatal(err)
		}
		r2, err := s.Deposit(ctx, id, 10, "k")
		if err != nil {
			t.Fatal(err)
		}
		if r1.Transaction.ID != r2.Transaction.ID || r1.Entries[0] != r2.Entries[0] || r2.Entries[0].ID == 0 {
			t.Fatalf("replay differs: %+v vs %+v", r1, r2)
		}
		if balance(t, s, id) != 110 {
			t.Fatalf("balance = %d", balance(t, s, id))
		}
	})

	t.Run("same key different params conflicts", func(t *testing.T) {
		s, _ := newTestService(t)
		id := mustOpen(t, s, 100)
		s.Deposit(ctx, id, 10, "k")
		if _, err := s.Deposit(ctx, id, 11, "k"); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("same key different operation conflicts", func(t *testing.T) {
		s, _ := newTestService(t)
		id := mustOpen(t, s, 100)
		s.Deposit(ctx, id, 10, "k")
		if _, err := s.Withdraw(ctx, id, 10, "k"); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("failed op does not use up key", func(t *testing.T) {
		s, _ := newTestService(t)
		id := mustOpen(t, s, 100)
		if _, err := s.Withdraw(ctx, id, 150, "k"); !errors.Is(err, domain.ErrInsufficientFunds) {
			t.Fatalf("err = %v", err)
		}
		s.Deposit(ctx, id, 50, "")
		if _, err := s.Withdraw(ctx, id, 150, "k"); err != nil {
			t.Fatalf("retry err = %v", err)
		}
		if balance(t, s, id) != 0 {
			t.Fatalf("balance = %d", balance(t, s, id))
		}
	})

	t.Run("withdraw replay after drain returns stored receipt", func(t *testing.T) {
		s, _ := newTestService(t)
		id := mustOpen(t, s, 100)
		r1, _ := s.Withdraw(ctx, id, 100, "k")
		r2, err := s.Withdraw(ctx, id, 100, "k")
		if err != nil || r1.Transaction.ID != r2.Transaction.ID {
			t.Fatalf("replay err = %v", err)
		}
	})

	t.Run("create account replay returns same account", func(t *testing.T) {
		s, _ := newTestService(t)
		a1, _, _ := s.CreateAccount(ctx, "Alice", 100, "k")
		s.Deposit(ctx, a1.ID, 5, "")
		a2, _, err := s.CreateAccount(ctx, " Alice ", 100, "k")
		if err != nil || a1.ID != a2.ID {
			t.Fatalf("replay err = %v, ids %s vs %s", err, a1.ID, a2.ID)
		}
		if _, _, err := s.CreateAccount(ctx, "Bob", 100, "k"); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("different owner err = %v", err)
		}
	})

	t.Run("replay with cancelled ctx returns ctx error", func(t *testing.T) {
		s, _ := newTestService(t)
		id := mustOpen(t, s, 100)
		s.Deposit(ctx, id, 10, "k")
		if _, err := s.Deposit(cancelled(), id, 10, "k"); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("key in flight is rejected", func(t *testing.T) {
		s, store := newTestService(t)
		id := mustOpen(t, s, 100)
		unlock, _ := store.LockKey("k")
		if _, err := s.Deposit(ctx, id, 10, "k"); !errors.Is(err, domain.ErrRequestInProgress) {
			t.Fatalf("err = %v", err)
		}
		unlock()
		if _, err := s.Deposit(ctx, id, 10, "k"); err != nil {
			t.Fatalf("after release err = %v", err)
		}
	})
}
