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

package backends

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// SessionRecord is a logical session's durable identity and last activity.
type SessionRecord struct {
	ID      uuid.UUID
	User    [32]byte
	LastUse time.Time
	Ended   bool
}

// SessionCatalog stores refreshed logical sessions.
type SessionCatalog interface {
	RefreshSessions(ctx context.Context, records []SessionRecord, cutoff time.Time) error
	ListSessions(ctx context.Context, users [][32]byte, cutoff time.Time) ([]SessionRecord, error)
}

// SessionCatalogBackend provides optional durable logical session storage.
type SessionCatalogBackend interface {
	SessionCatalog() SessionCatalog
}

func (bc *backendContract) SessionCatalog() SessionCatalog {
	if b, ok := bc.b.(SessionCatalogBackend); ok {
		return b.SessionCatalog()
	}
	return nil
}

// CommitIdentity scopes a transaction number to the authenticated session.
type CommitIdentity struct {
	ID     uuid.UUID
	User   [32]byte
	Number int64
}

type commitIdentityKey struct{}

// WithCommitIdentity identifies explicit client transactions to storage.
func WithCommitIdentity(ctx context.Context, key CommitIdentity) context.Context {
	return context.WithValue(ctx, commitIdentityKey{}, key)
}

// TransactionIdentity returns false for internal backend transactions.
func TransactionIdentity(ctx context.Context) (CommitIdentity, bool) {
	key, ok := ctx.Value(commitIdentityKey{}).(CommitIdentity)
	return key, ok
}

// CommitCatalog returns the latest committed number and its durability request.
// A missing record cannot establish that a transaction rolled back.
type CommitCatalog interface {
	LastCommit(context.Context, CommitIdentity) (number int64, durable, found bool, err error)
}

var (
	ErrAlreadyCommitted = errors.New("transaction already committed in storage")
	ErrOlderTransaction = errors.New("transaction predates a stored commit")
)
