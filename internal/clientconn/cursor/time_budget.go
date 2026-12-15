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

package cursor

import (
	"context"
	"sync"
	"time"
)

// TimeBudget limits cumulative execution time across the batches of a cursor.
type TimeBudget struct {
	ctx       context.Context
	cancel    context.CancelCauseFunc
	mu        sync.Mutex
	remaining time.Duration
}

// NewTimeBudget returns an execution context and an inactive time budget.
// A zero limit leaves the supplied context in use.
func NewTimeBudget(parent context.Context, limit time.Duration) (context.Context, *TimeBudget) {
	if limit == 0 {
		return parent, nil
	}
	ctx, cancel := context.WithCancelCause(parent)
	return ctx, &TimeBudget{ctx: ctx, cancel: cancel, remaining: limit}
}

// Start starts timing an active batch. The caller must invoke the returned
// function once when the batch has finished. No timer runs between batches.
func (b *TimeBudget) Start() func() {
	if b == nil {
		return func() {}
	}
	b.mu.Lock()
	started := time.Now()
	if b.remaining <= 0 {
		b.cancel(context.DeadlineExceeded)
		return b.mu.Unlock
	}

	fired := make(chan struct{})
	timer := time.AfterFunc(b.remaining, func() {
		b.cancel(context.DeadlineExceeded)
		close(fired)
	})
	return func() {
		elapsed := time.Since(started)
		if !timer.Stop() {
			<-fired
		}
		b.remaining = max(0, b.remaining-elapsed)
		b.mu.Unlock()
	}
}

// Expired reports whether the execution-time budget was exhausted.
func (b *TimeBudget) Expired() bool {
	return b != nil && context.Cause(b.ctx) == context.DeadlineExceeded
}

// Close releases the execution context when the cursor is closed.
func (b *TimeBudget) Close() {
	if b != nil {
		b.cancel(nil)
	}
}
