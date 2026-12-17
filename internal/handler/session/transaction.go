// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
)

var (
	ErrTransactionSessionRequired  = errors.New("transactions require a logical session")
	ErrTransactionTooOld           = errors.New("transaction number is older than the session's last transaction")
	ErrTransactionCommitted        = errors.New("transaction has already been committed")
	ErrNoSuchTransaction           = errors.New("no active transaction with that number")
	ErrTransactionNotStarted       = fmt.Errorf("%w: transaction was not started", ErrNoSuchTransaction)
	ErrTransactionRolledBack       = fmt.Errorf("%w: transaction rolled back", ErrNoSuchTransaction)
	ErrTransactionDatabaseMismatch = errors.New("transaction operations must use the same database")
	ErrTransactionAlreadyStarted   = errors.New("transaction already started")
)

type transactionLifetimeKey struct{}

// TransactionLifetime identifies the active transaction and is canceled when it
// ends. It is nil for operations outside transactions.
func TransactionLifetime(ctx context.Context) context.Context {
	lifetime, _ := ctx.Value(transactionLifetimeKey{}).(context.Context)
	return lifetime
}

type snapshotConcernKey struct{}

// TransactionSnapshot reports the read concern chosen on the first command.
func TransactionSnapshot(ctx context.Context) bool {
	lifetime := TransactionLifetime(ctx)
	return lifetime != nil && lifetime.Value(snapshotConcernKey{}) == true
}

type transaction struct {
	started       time.Time
	active        time.Duration
	number        int64
	database      string
	ctx           context.Context
	cancel        context.CancelFunc
	storage       backends.Transaction
	committed     bool
	commitFailure error
	durable       bool
	rolledBack    bool
}

// abort releases the storage transaction while retaining its number.
func (tx *transaction) abort() error {
	storage := tx.storage
	tx.storage = nil
	defer tx.cancel()
	err := storage.Rollback()
	tx.rolledBack = err == nil
	return err
}

func (r *Registry) transactionSession(ctx context.Context, request *types.Document) (*sessionInfo, error) {
	id, err := getSessionUUID(request)
	if err != nil {
		return nil, err
	}
	if id == uuid.Nil {
		return nil, ErrTransactionSessionRequired
	}

	user := getUserID(ctx)
	r.rw.Lock()
	defer r.rw.Unlock()
	r.createOrUpdateSessions(ctx, user, []uuid.UUID{id})
	return r.sessions[user][id], nil
}

// RunTransaction runs an operation in the active transaction. A non-nil begin
// callback starts a transaction. An operation error aborts the transaction.
func (r *Registry) RunTransaction(ctx context.Context, request *types.Document, number int64, database string,
	begin func(context.Context) (backends.Transaction, error), run func(context.Context) error,
) error {
	s, err := r.transactionSession(ctx, request)
	if err != nil {
		return err
	}
	s.txnMu.Lock()
	defer s.txnMu.Unlock()

	if err = ctx.Err(); err != nil {
		return err
	}
	if s.ctx.Err() != nil {
		return ErrNoSuchTransaction
	}
	started := time.Now()
	tx := s.txn
	if s.retry != nil && number <= s.retry.number {
		return ErrTransactionTooOld
	}
	if tx != nil && number < tx.number {
		return ErrTransactionTooOld
	}
	if tx != nil && number == tx.number && tx.committed {
		return ErrTransactionCommitted
	}
	if begin != nil {
		if tx != nil && tx.number == number {
			return ErrTransactionAlreadyStarted
		}
		if tx != nil && tx.storage != nil {
			_ = tx.abort()
		}

		lifetime, cancel := context.WithTimeout(s.ctx, time.Minute)
		raw, _ := request.Get("readConcern")
		rc, _ := raw.(*types.Document)
		if level, _ := rc.Get("level"); level == "snapshot" {
			lifetime = context.WithValue(lifetime, snapshotConcernKey{}, true)
		}
		tx = &transaction{started: started, number: number, database: database, ctx: lifetime, cancel: cancel}
		s.txn = tx
		tx.storage, err = begin(lifetime)
		if err != nil {
			tx.rolledBack = errors.Is(err, backends.ErrTransactionConflict)
			cancel()
			return err
		}
		context.AfterFunc(lifetime, func() {
			s.txnMu.Lock()
			defer s.txnMu.Unlock()
			if tx.storage != nil {
				_ = tx.abort()
			}
		})
	}
	if tx != nil && tx.number == number && tx.rolledBack {
		return ErrTransactionRolledBack
	}
	if tx == nil || tx.number != number {
		return ErrTransactionNotStarted
	}
	if tx.storage == nil || tx.ctx.Err() != nil {
		return ErrNoSuchTransaction
	}

	defer func() { tx.active += time.Since(started) }()
	opCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(tx.ctx, cancel)
	defer stop()
	bound := context.WithValue(opCtx, transactionLifetimeKey{}, tx.ctx)
	if database == tx.database {
		switch request.Command() {
		case "create", "insert", "update", "findAndModify", "findandmodify":
			if lazy, ok := tx.storage.(backends.WriteTransaction); ok {
				err = lazy.PrepareWrite(bound)
			}
		}
		if err == nil {
			bound = tx.storage.Context(bound)
		}
	} else if multi, ok := tx.storage.(backends.MultiDatabaseTransaction); ok {
		bound, err = multi.ContextForDatabase(bound, database)
	} else {
		err = ErrTransactionDatabaseMismatch
	}
	if err == nil {
		err = run(bound)
	}
	// A buffered result may be ready without another storage call. Recheck
	// both lifetimes before accepting it, while we still hold the transaction lock.
	if err == nil {
		err = context.Cause(ctx)
	}
	if err == nil && tx.ctx.Err() != nil {
		err = ErrNoSuchTransaction
	}
	if err != nil {
		_ = tx.abort()
	}
	return err
}

// FinishTransaction commits or aborts the active transaction. A repeated commit
// for a transaction that committed successfully returns success.
func (r *Registry) FinishTransaction(ctx context.Context, request *types.Document, number int64, commit bool) error {
	s, err := r.transactionSession(ctx, request)
	if err != nil {
		return err
	}
	s.txnMu.Lock()
	defer s.txnMu.Unlock()

	if err = ctx.Err(); err != nil {
		return err
	}
	tx := s.txn
	if s.ctx.Err() != nil {
		return ErrNoSuchTransaction
	}
	if s.retry != nil && number <= s.retry.number {
		return ErrTransactionTooOld
	}
	if tx == nil && s.retry == nil {
		// Expiry or a restart can erase the outcome of an earlier commit.
		return ErrNoSuchTransaction
	}
	if tx == nil || number > tx.number {
		return ErrTransactionNotStarted
	}
	if number < tx.number {
		return ErrTransactionTooOld
	}
	// Retry only the reply. Never retain private driver error details.
	if commit && tx.commitFailure != nil {
		return tx.commitFailure
	}
	// Missing session state or a failed commit cannot prove rollback.
	if tx.rolledBack {
		return ErrTransactionRolledBack
	}
	var durable bool
	if value, _ := request.Get("writeConcern"); commit && value != nil {
		if wc, ok := value.(*types.Document); ok {
			journal, _ := wc.Get("j")
			syncDisk, _ := wc.Get("fsync")
			durable = journal == true || syncDisk == true
		}
	}
	if tx.committed {
		if !commit {
			return ErrTransactionCommitted
		}
		if durable && !tx.durable {
			return backends.ErrDurableCommitUnsupported
		}
		return nil
	}
	if tx.storage == nil || tx.ctx.Err() != nil {
		return ErrNoSuchTransaction
	}
	if !commit {
		return tx.abort()
	}

	storage := tx.storage
	if durable {
		d, ok := storage.(backends.DurableTransaction)
		if !ok {
			return backends.ErrDurableCommitUnsupported
		}
		// Expiry and explicit session termination cancel the transaction
		// independently of the connection running commitTransaction.
		prepareCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(tx.ctx, cancel)
		err = d.RequireDurableCommit(prepareCtx)
		stop()
		cancel()
	}

	// A buffered durability check can succeed after cancellation. Only
	// abort before handing off to Commit. Once submitted, the storage
	// outcome determines what a repeated commit must report.
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	} else if tx.ctx.Err() != nil {
		err = ErrNoSuchTransaction
	}
	if err != nil {
		if !errors.Is(err, backends.ErrDurableCommitUnsupported) {
			_ = tx.abort()
		}
		return err
	}
	tx.durable = durable
	tx.storage = nil
	defer tx.cancel()
	err = storage.Commit()
	tx.committed = err == nil
	switch {
	case errors.Is(err, backends.ErrCommitResultUnknown):
		tx.commitFailure = backends.ErrCommitResultUnknown
	case errors.Is(err, backends.ErrOutOfDiskSpace):
		tx.commitFailure = backends.ErrOutOfDiskSpace
	case errors.Is(err, backends.ErrCommitRejected):
		tx.commitFailure = backends.ErrCommitRejected
	case errors.Is(err, backends.ErrTransactionConflict):
		tx.rolledBack = true
	}
	return err
}

// IdleTransaction describes an open transaction between statements.
type IdleTransaction struct {
	ID               uuid.UUID
	User             UserID
	Number           int64
	Started, Expires time.Time
	Open, Active     time.Duration
}

// IdleTransactions snapshots only the caller's live transactions. Never wait
// for a statement or commit, since those transactions are active.
func (r *Registry) IdleTransactions(ctx context.Context) []IdleTransaction {
	return r.VisibleIdleTransactions(ctx, false)
}

// VisibleIdleTransactions includes other principals only after authorization.
func (r *Registry) VisibleIdleTransactions(ctx context.Context, all bool) []IdleTransaction {
	user := getUserID(ctx)
	r.rw.RLock()
	defer r.rw.RUnlock()
	var result []IdleTransaction
	for principal, sessions := range r.sessions {
		if !all && principal != user {
			continue
		}
		for id, info := range sessions {
			if info.ended || time.Since(info.lastUsed) > r.timeout || !info.txnMu.TryLock() {
				continue
			}
			tx := info.txn
			if tx != nil && tx.storage != nil && tx.ctx.Err() == nil && info.ctx.Err() == nil {
				expires, _ := tx.ctx.Deadline()
				result = append(result, IdleTransaction{ID: id, User: principal, Number: tx.number,
					Started: tx.started, Expires: expires, Open: time.Since(tx.started), Active: tx.active})
			}
			info.txnMu.Unlock()
		}
	}
	return result
}

// RetryHistory belongs to one authenticated session and its latest write
// number. The handler mutation gate serializes statement access and the
// session lock protects transitions between transaction numbers.
type RetryHistory struct {
	number   int64
	Previous types.Timestamp
	Results  map[int32]RetryResult
	Bytes    int64
}

// RetryResult contains only the information needed to reconstruct a reply.
type RetryResult struct {
	Command, Namespace string
	Modified           int32
	Upsert             *types.Document
	Image              *types.Document
}

// PrepareRetryableWrite releases the previous transaction's mutation gate
// before a newer write waits on it. Check the bound session generation so
// a queued write cannot abort a replacement session's transaction.
func (r *Registry) PrepareRetryableWrite(ctx, bound context.Context, lsid any, number int64) error {
	id, err := parseSessionUUID(lsid)
	if err != nil {
		return err
	}
	user := getUserID(ctx)
	r.rw.RLock()
	s := r.sessions[user][id]
	r.rw.RUnlock()
	if s == nil || s.ctx != bound {
		return context.Canceled
	}
	if !s.txnMu.TryLock() {
		return backends.ErrTransactionConflict
	}
	defer s.txnMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := bound.Err(); err != nil {
		return err
	}
	if s.txn == nil {
		return nil
	}
	if number <= s.txn.number {
		return ErrTransactionTooOld
	}
	if s.txn.storage != nil {
		return s.txn.abort()
	}
	return nil
}

// RetryableWrite gets the session history while the handler owns the mutation
// gate. Never wait here for a transaction that may itself be waiting on it.
func (r *Registry) RetryableWrite(ctx context.Context, request *types.Document, number int64) (*RetryHistory, error) {
	s, err := r.transactionSession(ctx, request)
	if err != nil {
		return nil, err
	}
	if !s.txnMu.TryLock() {
		return nil, backends.ErrTransactionConflict
	}
	defer s.txnMu.Unlock()
	if s.txn != nil && number <= s.txn.number || s.retry != nil && number < s.retry.number {
		return nil, ErrTransactionTooOld
	}
	if s.retry == nil || number > s.retry.number {
		s.retry = &RetryHistory{number: number, Results: make(map[int32]RetryResult)}
	}
	return s.retry, nil
}
