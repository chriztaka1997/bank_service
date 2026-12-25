package domain

import "errors"

var (
	ErrInvalidAmount       = errors.New("amount must be greater than zero")
	ErrInvalidOwner        = errors.New("owner name must not be empty")
	ErrAccountNotFound     = errors.New("account not found")
	ErrAccountExists       = errors.New("account already exists")
	ErrInsufficientFunds   = errors.New("insufficient funds")
	ErrSameAccount         = errors.New("cannot transfer to the same account")
	ErrIdempotencyConflict = errors.New("idempotency key already used with different parameters")
	ErrBalanceOverflow     = errors.New("balance would overflow")
	ErrRequestInProgress   = errors.New("a request with this idempotency key is in progress")
)
