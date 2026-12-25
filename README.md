# bank_service

An in-memory Go library that simulates basic banking: open an account with an initial
deposit, deposit, withdraw (no overdrafts), transfer, and check the balance. It is safe
for concurrent use and keeps an append-only audit trail.

Standard library only. Requires Go 1.24+.

## Usage

```go
import (
    "github.com/chriztaka1997/bank_service/repository/memory"
    "github.com/chriztaka1997/bank_service/service"
)

bank := service.New(memory.New())

alice, _, err := bank.CreateAccount(ctx, "Alice", 10_000, "open-alice") // $100.00
receipt, err := bank.Deposit(ctx, alice.ID, 2_500, "dep-1")
receipt, err = bank.Withdraw(ctx, alice.ID, 1_000, "wd-1")
receipt, err = bank.Transfer(ctx, alice.ID, bobID, 4_000, "tr-1")
balance, err := bank.Balance(ctx, alice.ID)
entries, err := bank.Statement(ctx, alice.ID) // ledger, oldest first
```

### Demo

`go run ./cmd/demo` runs every operation (including a retried deposit that is applied once
and a rejected overdraft), then prints each account's balance and ledger. Amounts are in cents.

```
rejected: insufficient funds
Alice balance: 8500
  +10000 -> 10000
   +2500 -> 12500
   -4000 -> 8500
Bob balance: 8000
   +5000 -> 5000
   -1000 -> 4000
   +4000 -> 8000
```

`example_test.go` runs the same steps as a Go example test. `go test` compares its printed
output with the `// Output:` block and fails if they differ, so the demo can't drift out of
date. It prints only PASS/FAIL, which is why the runnable demo exists.

### Tests

```sh
make test   # go test -race -count=1 ./...
make vet
```

### Errors

Errors are package-level values in `domain`; check them with `errors.Is`:
`ErrInvalidAmount`, `ErrInvalidOwner`, `ErrAccountNotFound`, `ErrInsufficientFunds`,
`ErrSameAccount`, `ErrIdempotencyConflict`, `ErrRequestInProgress`, `ErrBalanceOverflow`.

## Design

### Layers
| Package | Role |
|---|---|
| `domain` | Types (`Account`, `Transaction`, `LedgerEntry`, `Receipt`) and errors. |
| `service` | Business rules: validation, overdraft and overflow checks, idempotency, lock order. |
| `repository` | Storage interface, including the central locks. |
| `repository/memory` | In-memory implementation. Data lives only as long as the process. |

The service never touches maps directly, so a database-backed repository can replace
`memory` without changing the service.

### Money
Amounts are `int64` in minor units (cents): `$12.34` is `1234`. Floats can't represent
most decimals exactly (`0.1 + 0.2 != 0.3`), and the errors add up. Amounts must be `> 0`.
A credit that would overflow `int64` returns `ErrBalanceOverflow`.

### Concurrency
- **Per-account locks**, held by the repository and shared by every `Service` using it
  (the in-memory equivalent of `SELECT ... FOR UPDATE`). Writes to different accounts
  run in parallel; writes to the same account run one at a time.
- **Transfers lock both accounts in sorted id order**, so `A→B` and `B→A` running at the
  same time can't deadlock.
- **Lock order** is always idempotency key, then accounts sorted by id.
- Under the lock, the service re-reads the balance, checks the rule, and calls `Commit`.
- **`Commit` is atomic**: the store validates the whole change before applying any of it,
  under one store mutex, so readers never see a balance without its ledger entry.
- **`Balance`** takes the account's read lock, so it waits for an in-flight write to the
  same account and returns the result. This is a deliberate choice: the atomic `Commit`
  alone already guarantees a consistent, latest-committed read.
- `context.Context` is checked on entry and again before `Commit`. Waiting on a busy
  account's mutex can't be cancelled.

### Audit trail
- `Transaction`: one record per operation (`OPEN`, `DEPOSIT`, `WITHDRAWAL`, `TRANSFER`).
- `LedgerEntry`: one record per balance movement, with a signed amount and `BalanceAfter`.
  A transfer writes a debit and a credit. Entries are stored per account, oldest first.
- Nothing is ever updated or deleted. Reads return copies, so caller code can't change
  stored history.
- Invariants (checked by `TestRandomMixKeepsAuditInvariants`): each account's balance
  equals the sum of its ledger, each transfer nets to zero, and money is conserved.
- Rejected operations return an error and record nothing.

### Idempotency
Every write takes an optional key (`""` = none). Keys are global across operations and accounts.
- Same key and same parameters: returns the original result without applying it again.
- Same key and different parameters (or a different operation): `ErrIdempotencyConflict`.
- A failed operation doesn't use up its key, so it can be retried.
- While a request is running, its key sits in an in-flight set (like Redis `SET NX` / `DEL`).
  A concurrent duplicate gets `ErrRequestInProgress` instead of waiting. The key is removed
  when the request ends, so the set only holds running requests.

## Trade-offs and future work
- **Persistence**: data is lost when the process exits. A Postgres repository would use
  `SELECT ... FOR UPDATE` in id order, `CHECK (balance >= 0)`, and `UNIQUE (idempotency_key)`.
- `Commit` calls are briefly serialised on one store mutex. A sharded store would remove that.
- Account locks are kept for the process lifetime (one per account).
- Out of scope: multi-currency (add `Currency` plus a decimal-places table), closing or
  freezing accounts, and an account-details getter.

## AI usage
I used Claude Code (Anthropic) throughout:
- **Planning and design discussion**: the layering, the locking model, the audit schema
  and idempotency. I made the decisions, e.g. pure in-memory storage, central locks in
  the repository, an in-flight key set modelled on Redis locks, and `int64` cents.
- **Plan review**: a reviewer agent audited the plan before coding and found issues
  (replayed receipts missing ledger IDs, int64 overflow, duplicated balance state,
  shallow copies, lost updates across services). They were fixed in the plan.
- **Implementation and tests**: Claude wrote the code and tests from the agreed plan.
  I reviewed the result.
