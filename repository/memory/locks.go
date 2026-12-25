package memory

import (
	"slices"
	"sync"

	"github.com/chriztaka1997/bank_service/domain"
)

type locker struct {
	mu       sync.Mutex
	accounts map[string]*sync.RWMutex
	inflight map[string]struct{}
}

func newLocker() locker {
	return locker{accounts: map[string]*sync.RWMutex{}, inflight: map[string]struct{}{}}
}

// account returns the account's lock, creating it on first use.
// Callers check the account exists first, so this is bounded by the number of accounts.
func (l *locker) account(id string) *sync.RWMutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, ok := l.accounts[id]
	if !ok {
		m = &sync.RWMutex{}
		l.accounts[id] = m
	}
	return m
}

func (l *locker) LockAccounts(ids ...string) func() {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	locks := make([]*sync.RWMutex, len(ids))
	for i, id := range ids {
		locks[i] = l.account(id)
		locks[i].Lock()
	}
	return func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].Unlock()
		}
	}
}

func (l *locker) RLockAccount(id string) func() {
	m := l.account(id)
	m.RLock()
	return m.RUnlock
}

// LockKey adds key to the in-flight set and returns a func that removes it.
// The set only holds keys of requests that are running, so it doesn't grow.
func (l *locker) LockKey(key string) (func(), error) {
	if key == "" {
		return func() {}, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.inflight[key]; ok {
		return nil, domain.ErrRequestInProgress
	}
	l.inflight[key] = struct{}{}
	return func() {
		l.mu.Lock()
		delete(l.inflight, key)
		l.mu.Unlock()
	}, nil
}
