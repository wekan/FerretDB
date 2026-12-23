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
	"log/slog"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/exp/maps"

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/debugbuild"
)

// Parts of Prometheus metric names.
const (
	namespace = "ferretdb"
	subsystem = "cursors"

	defaultIdleTimeout = 10 * time.Minute
)

// Global last cursor ID.
var lastCursorID atomic.Uint32

func init() {
	// to make debugging easier
	if !debugbuild.Enabled {
		lastCursorID.Store(rand.Uint32())
	}
}

// Registry stores cursors.
//
//nolint:vet // for readability
type Registry struct {
	rw          sync.RWMutex
	m           map[int64]*Cursor
	idleTimeout time.Duration

	l  *slog.Logger
	wg sync.WaitGroup

	created  *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewRegistry creates a new Registry.
func NewRegistry(l *slog.Logger) *Registry {
	return &Registry{
		m:           map[int64]*Cursor{},
		idleTimeout: defaultIdleTimeout,
		l:           l,
		created: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Subsystem: subsystem,
				Name:      "created_total",
				Help:      "Total number of cursors created.",
			},
			[]string{"type", "db", "collection", "username"},
		),
		duration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Subsystem: subsystem,
				Name:      "duration_seconds",
				Help:      "Cursors lifetime in seconds.",
				Buckets: []float64{
					(1 * time.Millisecond).Seconds(),
					(5 * time.Millisecond).Seconds(),
					(10 * time.Millisecond).Seconds(),
					(25 * time.Millisecond).Seconds(),
					(50 * time.Millisecond).Seconds(),
					(100 * time.Millisecond).Seconds(),
					(250 * time.Millisecond).Seconds(),
					(500 * time.Millisecond).Seconds(),
					(1000 * time.Millisecond).Seconds(),
					(2500 * time.Millisecond).Seconds(),
					(5000 * time.Millisecond).Seconds(),
					(10000 * time.Millisecond).Seconds(),
				},
			},
			[]string{"type", "db", "collection", "username"},
		),
	}
}

// Close waits for all cursors to be closed and removed from the registry.
func (r *Registry) Close() {
	r.wg.Wait()
}

// NewParams represent parameters for NewCursor.
type NewParams struct {
	// Cancel releases the operation context retained by this cursor, if any.
	Cancel context.CancelCauseFunc

	// Budget carries the originating command time limit across ordinary cursor batches.
	Budget *TimeBudget

	// Candidates counts source documents consumed before filtering. When
	// present, ReadBatch drains this counter under the iterator lock.
	Candidates *int64
	// FindKeys tracks distinct logical index entries consumed by the current batch.
	FindKeys *KeyCount

	// Aggregate records cumulative measurements for profiled pipelines.
	Aggregate *AggregateStats
	// PlanSummary is the originating query plan for profiler getMore records.
	PlanSummary string
	// PlanIndexes holds selected index names for multi-branch finds.
	PlanIndexes []string

	// Data stored, but not used by this package.
	// Used to pass *handler.findCursorData between `find` and `getMore` command implementations.
	// Stored as any to avoid dependency cycle.
	Data any

	// those fields are used for limited authorization checks
	// before we implement proper authz and/or sessions
	DB            string
	Collection    string
	Owner         conninfo.Principal
	Origin        string
	CatalogAction string   // Required for a metadata-only pipeline.
	ReadSources   []string // Collections required to continue a read-only aggregate.

	Type            Type
	ShowRecordID    bool
	NoCursorTimeout bool
	Session         *session.CursorSession
	Transaction     context.Context // Identity of the transaction that opened the cursor.

	_ struct{} // prevent unkeyed literals
}

// NewCursor creates and stores a new cursor.
//
// The cursor of any type will be closed automatically when a given context is canceled,
// even if the cursor is not being used at that time.
func (r *Registry) NewCursor(ctx context.Context, iter types.DocumentsIterator, params *NewParams) *Cursor {
	r.rw.Lock()
	defer r.rw.Unlock()

	// use global, sequential, positive, short cursor IDs to make debugging easier
	var id int64
	for id == 0 || r.m[id] != nil {
		id = int64(lastCursorID.Add(1))
	}

	r.l.DebugContext(
		ctx,
		"Creating cursor",
		slog.Int64("id", id),
		slog.String("type", params.Type.String()),
		slog.String("db", params.DB),
		slog.String("collection", params.Collection),
		slog.String("username", params.Owner.Username),
	)

	r.created.WithLabelValues(params.Type.String(), params.DB, params.Collection, params.Owner.Username).Inc()

	c := newCursor(id, iter, params, r)
	r.m[id] = c

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		if params.Cancel != nil {
			defer params.Cancel(nil)
		}

		select {
		case <-ctx.Done():
			r.CloseAndRemove(c)
		case <-params.Session.Context().Done():
			if params.Cancel != nil {
				params.Cancel(nil)
			}
			r.CloseAndRemove(c)
		case <-c.removed: // for c.Close() and normal cursors
		}

		<-c.removed
	}()

	return c
}

// Get returns stored cursor by ID, or nil.
func (r *Registry) Get(id int64) *Cursor {
	r.rw.RLock()
	defer r.rw.RUnlock()

	return r.m[id]
}

// All returns a shallow copy of all stored cursors.
func (r *Registry) All() []*Cursor {
	r.rw.RLock()
	defer r.rw.RUnlock()

	return maps.Values(r.m)
}

// CloseAndRemove closes the given cursors, then removes it from the registry.
func (r *Registry) CloseAndRemove(c *Cursor) {
	c.stopIdleTimer()
	c.Close()

	r.rw.Lock()
	defer r.rw.Unlock()

	if r.m[c.ID] == nil {
		return
	}

	d := time.Since(c.created)
	r.l.Debug(
		"Removing cursor",
		slog.Int64("id", c.ID),
		slog.String("type", c.Type.String()),
		slog.Int("total", len(r.m)),
		slog.Duration("duration", d),
	)

	r.duration.WithLabelValues(c.Type.String(), c.DB, c.Collection, c.Owner.Username).Observe(d.Seconds())

	delete(r.m, c.ID)
	close(c.removed)
}

// Describe implements [prometheus.Collector].
func (r *Registry) Describe(ch chan<- *prometheus.Desc) {
	r.created.Describe(ch)
	r.duration.Describe(ch)
}

// Collect implements [prometheus.Collector].
func (r *Registry) Collect(ch chan<- prometheus.Metric) {
	r.created.Collect(ch)
	r.duration.Collect(ch)
}

// check interfaces
var (
	_ prometheus.Collector = (*Registry)(nil)
)
