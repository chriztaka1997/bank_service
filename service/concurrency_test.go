package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chriztaka1997/bank_service/domain"
)

// run starts n goroutines running f(i) and fails the test if they don't finish in time
// (a deadlock guard).
func run(t *testing.T, n int, timeout time.Duration, f func(i int)) {
	t.Helper()
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() { defer wg.Done(); f(i) }()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out: possible deadlock")
	}
}

func TestConcurrentDepositsSameAccount(t *testing.T) {
	s, _ := newTestService(t)
	id := mustOpen(t, s, 1000)
	run(t, 100, 5*time.Second, func(int) {
		if _, err := s.Deposit(context.Background(), id, 1, ""); err != nil {
			t.Error(err)
		}
	})
	if b := balance(t, s, id); b != 1100 {
		t.Fatalf("balance = %d, want 1100", b)
	}
	if n := ledgerLen(t, s, id); n != 101 {
		t.Fatalf("ledger entries = %d, want 101", n)
	}
}

func TestConcurrentWithdrawalsNeverOverdraw(t *testing.T) {
	s, _ := newTestService(t)
	id := mustOpen(t, s, 50)
	var ok, insufficient atomic.Int64
	run(t, 100, 5*time.Second, func(int) {
		_, err := s.Withdraw(context.Background(), id, 1, "")
		switch {
		case err == nil:
			ok.Add(1)
		case errors.Is(err, domain.ErrInsufficientFunds):
			insufficient.Add(1)
		default:
			t.Error(err)
		}
	})
	if ok.Load() != 50 || insufficient.Load() != 50 || balance(t, s, id) != 0 {
		t.Fatalf("ok=%d insufficient=%d balance=%d", ok.Load(), insufficient.Load(), balance(t, s, id))
	}
}

func TestOppositeTransfersDoNotDeadlock(t *testing.T) {
	s, _ := newTestService(t)
	a, b := mustOpen(t, s, 10_000), mustOpen(t, s, 10_000)
	run(t, 1000, 5*time.Second, func(i int) {
		from, to := a, b
		if i%2 == 1 {
			from, to = b, a
		}
		if _, err := s.Transfer(context.Background(), from, to, 1, ""); err != nil {
			t.Error(err)
		}
	})
	if total := balance(t, s, a) + balance(t, s, b); total != 20_000 {
		t.Fatalf("total = %d, want 20000", total)
	}
}

// Holding A's lock must block work on A only; B keeps running.
func TestDifferentAccountsRunInParallel(t *testing.T) {
	s, store := newTestService(t)
	a, b := mustOpen(t, s, 100), mustOpen(t, s, 100)
	ctx := context.Background()

	unlockA := store.LockAccounts(a)

	bDone := make(chan error, 1)
	go func() {
		if _, err := s.Deposit(ctx, b, 10, ""); err != nil {
			bDone <- err
			return
		}
		_, err := s.Balance(ctx, b)
		bDone <- err
	}()
	select {
	case err := <-bDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("work on B was blocked by A's lock")
	}

	aDone := make(chan int64, 1)
	go func() {
		bal, _ := s.Balance(ctx, a)
		aDone <- bal
	}()
	select {
	case <-aDone:
		t.Fatal("Balance(A) returned while A was locked")
	case <-time.After(50 * time.Millisecond):
	}

	unlockA()
	select {
	case bal := <-aDone:
		if bal != 100 {
			t.Fatalf("balance A = %d", bal)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Balance(A) didn't return after unlock")
	}
}

// Locks live in the repository, so two Services on one store don't lose updates.
func TestTwoServicesShareLocks(t *testing.T) {
	s1, store := newTestService(t)
	s2 := New(store)
	id := mustOpen(t, s1, 1)
	run(t, 200, 5*time.Second, func(i int) {
		svc := s1
		if i%2 == 1 {
			svc = s2
		}
		if _, err := svc.Deposit(context.Background(), id, 1, ""); err != nil {
			t.Error(err)
		}
	})
	if b := balance(t, s1, id); b != 201 {
		t.Fatalf("balance = %d, want 201", b)
	}
}

func TestConcurrentSameIdempotencyKey(t *testing.T) {
	s, _ := newTestService(t)
	id := mustOpen(t, s, 100)
	var mu sync.Mutex
	var txIDs = map[string]bool{}
	var succeeded atomic.Int64
	run(t, 50, 5*time.Second, func(int) {
		r, err := s.Deposit(context.Background(), id, 10, "same-key")
		switch {
		case err == nil:
			succeeded.Add(1)
			mu.Lock()
			txIDs[r.Transaction.ID] = true
			mu.Unlock()
		case errors.Is(err, domain.ErrRequestInProgress):
		default:
			t.Error(err)
		}
	})
	if succeeded.Load() == 0 || len(txIDs) != 1 {
		t.Fatalf("succeeded=%d distinct receipts=%d", succeeded.Load(), len(txIDs))
	}
	if b := balance(t, s, id); b != 110 {
		t.Fatalf("balance = %d, want 110", b)
	}
}

func TestConcurrentCreateAccountSameKey(t *testing.T) {
	s, _ := newTestService(t)
	var mu sync.Mutex
	ids := map[string]bool{}
	run(t, 50, 5*time.Second, func(int) {
		acc, _, err := s.CreateAccount(context.Background(), "Alice", 100, "open-key")
		if err == nil {
			mu.Lock()
			ids[acc.ID] = true
			mu.Unlock()
		} else if !errors.Is(err, domain.ErrRequestInProgress) {
			t.Error(err)
		}
	})
	if len(ids) != 1 {
		t.Fatalf("created %d distinct accounts, want 1", len(ids))
	}
}

// A random mix of every operation, with readers running alongside, must keep the
// audit invariants: balance == sum of ledger, transfers net to zero, money is conserved.
func TestRandomMixKeepsAuditInvariants(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	const nAccounts = 5
	ids := make([]string, nAccounts)
	for i := range ids {
		ids[i] = mustOpen(t, s, 1000)
	}

	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, id := range ids {
					if b, err := s.Balance(ctx, id); err != nil || b < 0 {
						t.Errorf("balance=%d err=%v", b, err)
					}
				}
			}
		}()
	}

	run(t, 2000, 10*time.Second, func(i int) {
		r := rand.New(rand.NewPCG(uint64(i), 0))
		a, b := ids[r.IntN(nAccounts)], ids[r.IntN(nAccounts)]
		amt := int64(r.IntN(200) + 1)
		key := ""
		if r.IntN(4) == 0 {
			key = fmt.Sprintf("k%d", r.IntN(50))
		}
		// Rejected ops (overdraft, key conflicts, same account) are expected and ignored.
		switch r.IntN(3) {
		case 0:
			s.Deposit(ctx, a, amt, key)
		case 1:
			s.Withdraw(ctx, a, amt, key)
		default:
			s.Transfer(ctx, a, b, amt, key)
		}
	})
	close(stop)
	readers.Wait()

	byTx := map[string][]domain.LedgerEntry{}
	var total int64
	for _, id := range ids {
		entries, err := s.Statement(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for i, e := range entries {
			sum += e.Amount
			if e.BalanceAfter != sum {
				t.Fatalf("account %s entry %d: BalanceAfter=%d, running sum=%d", id, i, e.BalanceAfter, sum)
			}
			if i > 0 && e.ID <= entries[i-1].ID {
				t.Fatalf("ledger for %s is not in order", id)
			}
			byTx[e.TransactionID] = append(byTx[e.TransactionID], e)
		}
		if b := balance(t, s, id); b != sum {
			t.Fatalf("account %s: balance %d != ledger sum %d", id, b, sum)
		}
		total += sum
	}

	// Transfers have two entries that net to zero. Opens, deposits and withdrawals have
	// one, so the money in the system equals the sum of the single-entry transactions.
	var external int64
	for txID, entries := range byTx {
		switch len(entries) {
		case 1:
			external += entries[0].Amount
		case 2:
			if entries[0].Amount+entries[1].Amount != 0 {
				t.Fatalf("transfer %s does not net to zero: %+v", txID, entries)
			}
		default:
			t.Fatalf("transaction %s has %d entries", txID, len(entries))
		}
	}
	if total != external {
		t.Fatalf("money not conserved: total=%d, deposits-withdrawals=%d", total, external)
	}
}
