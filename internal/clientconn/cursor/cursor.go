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

// Package cursor provides access to cursor registry.
//
// The implementation of the cursor and registry is quite complicated and entangled.
// That's because there are many cases when the iterator (and the underlying database connection)
// must be closed to free resources, including when no handler and backend code is running;
// for example, when the client disconnects between `getMore` commands.
// At the same time, we want to shift complexity away from the handler and from backend implementations
// because they are already quite complex.
// The current design enables ease of use at the expense of the implementation complexity.
package cursor

import (
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/resource"
)

//go:generate ../../../bin/stringer -linecomment -type Type

// Type represents a cursor type.
type Type int

const (
	_ Type = iota

	// Normal represents a normal cursor.
	Normal

	// Tailable represents a tailable cursor.
	Tailable

	// TailableAwait represents a tailable and blocking cursor.
	TailableAwait
)

// Cursor allows clients to iterate over a result set (or multiple sets for tailable cursors).
//
// It implements types.DocumentsIterator interface by wrapping another iterator
// with additional metadata and registration in the registry.
//
// Closing the cursor closes the underlying iterator.
// For normal cursors, it also removes it from the registry.
// Tailable cursors are not removed in that case.
type Cursor struct {
	// the order of fields is weird to make the struct smaller due to alignment

	statsMu           sync.Mutex
	lastAccess        time.Time
	batchesReturned   int64
	documentsReturned int64
	idleTimer         *time.Timer // protected by statsMu
	idleDeadline      time.Time   // protected by statsMu
	activeBatches     int         // protected by statsMu
	closing           bool        // protected by statsMu

	created time.Time
	iter    types.DocumentsIterator // protected by m
	pending *types.Document         // read ahead for the next byte-limited batch, protected by m
	*NewParams
	r            *Registry
	l            *slog.Logger
	token        *resource.Token
	removed      chan struct{} // protected by m
	ID           int64
	lastRecordID int64 // protected by m
	m            sync.Mutex
}

// newCursor creates a new cursor.
func newCursor(id int64, iter types.DocumentsIterator, params *NewParams, r *Registry) *Cursor {
	if params.Type == 0 {
		panic("Cursor type must be specified")
	}

	c := &Cursor{
		ID:        id,
		iter:      iter,
		NewParams: params,
		r:         r,
		l:         r.l.With(slog.Int64("id", id), slog.String("type", params.Type.String())),
		created:   time.Now(),
		removed:   make(chan struct{}),
		token:     resource.NewToken(),
	}

	resource.Track(c, c.token)

	return c
}

// RecordBatch records a successfully prepared batch for currentOp.
func (c *Cursor) RecordBatch(documents int) {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	c.lastAccess = time.Now()
	c.batchesReturned++
	c.documentsReturned += int64(documents)
	if c.activeBatches == 0 {
		c.armIdleTimer()
	}
}

// BeginBatch marks a cursor as active before getMore uses it. It returns
// false if the cursor is already being removed.
func (c *Cursor) BeginBatch() bool {
	c.statsMu.Lock()
	if c.closing {
		c.statsMu.Unlock()
		return false
	}
	if !c.idleDeadline.IsZero() && !time.Now().Before(c.idleDeadline) {
		c.closing = true
		c.statsMu.Unlock()
		c.r.CloseAndRemove(c)
		return false
	}
	c.activeBatches++
	c.idleDeadline = time.Time{}
	if c.idleTimer != nil {
		c.idleTimer.Stop()
	}
	c.statsMu.Unlock()
	return true
}

// EndBatch makes a cursor eligible for idle expiration after getMore returns.
func (c *Cursor) EndBatch() {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	c.activeBatches--
	if c.activeBatches == 0 {
		c.armIdleTimer()
	}
}

// armIdleTimer starts a new idle period. The caller holds statsMu.
func (c *Cursor) armIdleTimer() {
	if c.closing || c.NoCursorTimeout || c.Session != nil {
		return
	}
	c.idleDeadline = time.Now().Add(c.r.idleTimeout)
	if c.idleTimer == nil {
		c.idleTimer = time.AfterFunc(time.Until(c.idleDeadline), c.expireIfIdle)
	} else {
		c.idleTimer.Reset(time.Until(c.idleDeadline))
	}
}

func (c *Cursor) expireIfIdle() {
	c.statsMu.Lock()
	if c.closing || c.idleDeadline.IsZero() || time.Now().Before(c.idleDeadline) {
		c.statsMu.Unlock()
		return
	}
	c.closing = true
	c.statsMu.Unlock()
	c.r.CloseAndRemove(c)
}

func (c *Cursor) stopIdleTimer() {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	c.closing = true
	if c.idleTimer != nil {
		c.idleTimer.Stop()
	}
}

// Diagnostics provides cursor statistics without locking the iterator.
// It returns nil until the first batch is ready.
func (c *Cursor) Diagnostics() *types.Document {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	if c.batchesReturned == 0 {
		return nil
	}
	return must.NotFail(types.NewDocument(
		"cursorId", c.ID, "createdDate", c.created.UTC(), "lastAccessDate", c.lastAccess.UTC(),
		"nBatchesReturned", c.batchesReturned, "nDocsReturned", c.documentsReturned,
	))
}

// Reset replaces the underlying iterator with a given one
// and advanced it until the last known record ID is reached.
//
// It should be used only with tailable cursors.
func (c *Cursor) Reset(iter types.DocumentsIterator) error {
	if c.Type != Tailable && c.Type != TailableAwait {
		panic("Reset called on non-tailable cursor")
	}

	c.m.Lock()
	defer c.m.Unlock()

	c.l.Debug("Resetting cursor")
	c.pending = nil
	if c.iter != nil {
		c.iter.Close()
		c.iter = nil
	}

	// Skipping previously delivered records must not change the checkpoint.
	// A getMore deadline can interrupt this scan; advancing via c.Next would
	// rewind lastRecordID and replay old records on the next retry.
	if c.lastRecordID != 0 {
		for {
			_, doc, err := iter.Next()
			if err != nil {
				iter.Close()
				return lazyerrors.Error(err)
			}
			if doc.RecordID() == c.lastRecordID {
				break
			}
		}
	}

	c.iter = iter
	return nil
}

// LastRecordID returns the checkpoint for a subsequent tailable query.
func (c *Cursor) LastRecordID() int64 {
	c.m.Lock()
	defer c.m.Unlock()
	return c.lastRecordID
}

// ReadBatch returns up to n documents and reports whether the iterator was
// exhausted. The BSON array is bounded by the batch size limit, with a single
// document allowed to exceed the target for an internally generated result.
func (c *Cursor) ReadBatch(n int64) (docs []*types.Document, exhausted bool, err error) {
	return c.ReadBatchMeasured(n, nil, nil)
}

// ReadBatchMeasured snapshots source reads before another batch can advance
// the iterator. A pending document is charged to the batch that fetched it.
func (c *Cursor) ReadBatchMeasured(n int64, examined *int64, keys *KeyCount) ([]*types.Document, bool, error) {
	return c.readBatchMeasured(n, types.MaxDocumentLen, examined, keys)
}

// KeyCount distinguishes measured zero from an unavailable count.
type KeyCount struct {
	Known bool
	Value int64
}

// AggregateStats accumulates source plans and batch totals until exhaustion.
type AggregateStats struct {
	Examined, Returned, Scans int64
	Tracked, Seeks, Keys      int64
	UnknownKeys               bool
	reportedKeys              int64
	Indexes                   []string
}

// KeyTotal excludes pipelines with an unmeasured input, including a
// native vector source that bypasses the document iterator.
func (a *AggregateStats) KeyTotal() KeyCount {
	return KeyCount{Known: !a.UnknownKeys && a.Scans+a.Seeks > 0 && a.Tracked == a.Examined, Value: a.Keys}
}

func (c *Cursor) readBatchMeasured(n, maxBytes int64, examined *int64, keys *KeyCount) (docs []*types.Document, exhausted bool, err error) {
	c.m.Lock()
	// A queued reader can arrive after exhaustion. Keep published totals immutable.
	active := c.iter != nil
	unlock := func() {
		if c.NewParams != nil && c.Candidates != nil {
			if examined != nil {
				*examined = *c.Candidates
			}
			if active && c.FindKeys != nil {
				if keys != nil {
					*keys = *c.FindKeys
				}
				c.FindKeys.Value = 0
			}
			if a := c.Aggregate; active && a != nil {
				a.Examined += *c.Candidates
				a.Returned += int64(len(docs))
				if keys != nil {
					*keys = a.KeyTotal()
					keys.Value -= a.reportedKeys
				}
				a.reportedKeys = a.Keys
			}
			*c.Candidates = 0
		}
		c.m.Unlock()
	}
	checkpoint := c.lastRecordID
	size := int64(5) // array length and trailing NUL
	for int64(len(docs)) < n {
		doc, nextErr := c.nextDocument()
		if nextErr != nil {
			exhausted = errors.Is(nextErr, iterator.ErrIteratorDone)
			if !exhausted {
				c.lastRecordID = checkpoint
				docs, err = nil, lazyerrors.Error(nextErr)
			}
			closed := c.closeIterator()
			unlock()
			if closed {
				c.finishClose()
			}
			return docs, exhausted, err
		}
		elementSize := bson.DocumentSize(doc) + int64(len(strconv.Itoa(len(docs)))+2)
		if len(docs) != 0 && size+elementSize > maxBytes {
			c.pending = doc
			break
		}
		docs = append(docs, doc)
		c.lastRecordID = doc.RecordID()
		size += elementSize
		if size >= maxBytes {
			break
		}
	}
	unlock()
	return docs, false, nil
}

// nextDocument reads without advancing the delivered record checkpoint.
// The caller holds c.m.
func (c *Cursor) nextDocument() (*types.Document, error) {
	if c.pending != nil {
		doc := c.pending
		c.pending = nil
		return doc, nil
	}
	if c.iter == nil {
		return nil, iterator.ErrIteratorDone
	}
	_, doc, err := c.iter.Next()
	if doc != nil && c.ShowRecordID {
		doc.Set("$recordId", doc.RecordID())
	}
	return doc, err
}

// Next implements types.DocumentsIterator interface.
func (c *Cursor) Next() (struct{}, *types.Document, error) {
	c.m.Lock()
	defer c.m.Unlock()

	doc, err := c.nextDocument()
	if doc != nil {
		c.lastRecordID = doc.RecordID()
	}
	return struct{}{}, doc, err
}

// Close implements types.DocumentsIterator interface.
// It closes the underlying iterator and removes normal cursors from the registry.
func (c *Cursor) Close() {
	c.m.Lock()
	closed := c.closeIterator()
	c.m.Unlock()
	if closed {
		c.finishClose()
	}
}

// closeIterator releases the underlying iterator. The caller holds c.m.
func (c *Cursor) closeIterator() bool {
	if c.iter == nil {
		return false
	}
	c.l.Debug("Closing cursor's iterator")
	c.pending = nil
	c.iter.Close()
	c.iter = nil
	return true
}

func (c *Cursor) finishClose() {
	if c.Type == Normal {
		c.r.CloseAndRemove(c)
	}
	resource.Untrack(c, c.token)
}

// check interfaces
var (
	_ types.DocumentsIterator = (*Cursor)(nil)
)
