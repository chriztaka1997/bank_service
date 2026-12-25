package bank_service_test

import (
	"context"
	"fmt"

	"github.com/chriztaka1997/bank_service/repository/memory"
	"github.com/chriztaka1997/bank_service/service"
)

// Example walks through every operation and prints each account's ledger.
// Amounts are in cents.
func Example() {
	ctx := context.Background()
	bank := service.New(memory.New())

	alice, _, _ := bank.CreateAccount(ctx, "Alice", 10_000, "open-alice")
	bob, _, _ := bank.CreateAccount(ctx, "Bob", 5_000, "open-bob")

	bank.Deposit(ctx, alice.ID, 2_500, "dep-1")
	bank.Deposit(ctx, alice.ID, 2_500, "dep-1") // retry with the same key: applied once
	bank.Withdraw(ctx, bob.ID, 1_000, "wd-1")
	bank.Transfer(ctx, alice.ID, bob.ID, 4_000, "tr-1")

	if _, err := bank.Withdraw(ctx, bob.ID, 1_000_000, ""); err != nil {
		fmt.Println("rejected:", err)
	}

	for _, acc := range []struct{ name, id string }{{"Alice", alice.ID}, {"Bob", bob.ID}} {
		bal, _ := bank.Balance(ctx, acc.id)
		fmt.Printf("%s balance: %d\n", acc.name, bal)
		entries, _ := bank.Statement(ctx, acc.id)
		for _, e := range entries {
			fmt.Printf("  %+6d -> %d\n", e.Amount, e.BalanceAfter)
		}
	}
	// Output:
	// rejected: insufficient funds
	// Alice balance: 8500
	//   +10000 -> 10000
	//    +2500 -> 12500
	//    -4000 -> 8500
	// Bob balance: 8000
	//    +5000 -> 5000
	//    -1000 -> 4000
	//    +4000 -> 8000
}
