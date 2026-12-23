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

package handler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// clusterTimestamp shares the single-member replica set's clock across
// connections. Keep it monotonic through wall clock adjustments and counter
// rollover. It is not a storage snapshot or a change stream resume position.
func (h *Handler) clusterTimestamp(now time.Time) types.Timestamp {
	if h.ReplSetName == "" {
		return 0
	}
	base := uint64(max(types.NewTimestamp(now, 1), h.applied.current()))
	for {
		prev := h.clusterClock.Load()
		next := max(base, prev+1)
		if h.clusterClock.CompareAndSwap(prev, next) {
			return types.Timestamp(next)
		}
	}
}

// observeJournalTime records only timestamps from the server's own change
// journal. A client-supplied timestamp must never advance either clock.
func (h *Handler) observeJournalTime(stamp types.Timestamp) {
	if h.ReplSetName == "" {
		return
	}
	for {
		prev := h.clusterClock.Load()
		if uint64(stamp) <= prev || h.clusterClock.CompareAndSwap(prev, uint64(stamp)) {
			return
		}
	}
}

// checkClusterTime bounds causal reads on a single-member replica set.
// Standalone handlers instead wait for local writes or the next idle tick.
func (h *Handler) checkClusterTime(target types.Timestamp) error {
	if h.ReplSetName == "" {
		return nil
	}
	known := max(types.Timestamp(h.clusterClock.Load()), h.applied.current(), types.NewTimestamp(time.Now(), 0))
	if target > known {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "readConcern afterClusterTime value must not be greater than the cluster time")
	}
	return nil
}

func (h *Handler) bindSystemVariables(ctx context.Context, vars *types.Document) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	vars.Set("NOW", now)
	vars.Set("USER_ROLES", common.ExpressionRoles(ctx))
	if stamp := h.clusterTimestamp(now); stamp != 0 {
		vars.Set("CLUSTER_TIME", stamp)
	}
}

func (h *Handler) bindPipelineSystemVariables(ctx context.Context, pipeline []any) error {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return stages.BindPipelineTimes(ctx, pipeline, now, h.clusterTimestamp(now))
}

// referencesSystemVariables detects command-scoped system variables so that queries
// without variables can keep using the ordinary filter and projection paths.
func referencesSystemVariables(value any) bool {
	switch value := value.(type) {
	case string:
		return value == "$$USER_ROLES" || strings.HasPrefix(value, "$$USER_ROLES.") || value == "$$NOW" || strings.HasPrefix(value, "$$NOW.") ||
			value == "$$CLUSTER_TIME" || strings.HasPrefix(value, "$$CLUSTER_TIME.")
	case *types.Document:
		iter := value.Iterator()
		defer iter.Close()
		for {
			_, operand, err := iter.Next()
			if err != nil {
				return false
			}
			if referencesSystemVariables(operand) {
				return true
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if referencesSystemVariables(must.NotFail(value.Get(i))) {
				return true
			}
		}
	}
	return false
}

// Legacy count and distinct do not install these variables, even on a
// replica set. Visit only expression slots so literal filters still work.
func validateLegacyReadPredicates(ctx context.Context, filter *types.Document) error {
	if referencesSystemVariables(filter) {
		if err := stages.ValidateLegacyQueryTime(ctx, filter); err != nil {
			return err
		}
	}
	return common.ValidateQueryPredicates(ctx, filter, false)
}

// localOperationClock orders completed mutations in one handler. Unlike
// $$CLUSTER_TIME it never advances from an incoming client timestamp.
type localOperationClock struct {
	mu      sync.Mutex
	last    types.Timestamp
	changed chan struct{}
}

// publish runs before the mutation gate is released.
func (c *localOperationClock) publish(now time.Time) {
	c.publishAt(types.NewTimestamp(now, 1))
}

// publishAt runs under the mutation gate after a write or a validated read barrier.
func (c *localOperationClock) publishAt(stamp types.Timestamp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = max(c.last+1, stamp)
	if c.changed != nil {
		close(c.changed)
		c.changed = nil
	}
}

func (c *localOperationClock) current() types.Timestamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// wait never owns the mutation gate. At an idle second boundary the local
// clock reaches increment zero. The caller must acquire the gate afterward
// so an in-flight writer finishes before storage takes the read snapshot.
func (c *localOperationClock) wait(ctx context.Context, target types.Timestamp) error {
	for {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		c.mu.Lock()
		now := time.Now()
		if max(c.last, types.NewTimestamp(now, 0)) >= target {
			c.mu.Unlock()
			return nil
		}
		if c.changed == nil {
			c.changed = make(chan struct{})
		}
		changed := c.changed
		c.mu.Unlock()
		boundary := target.Time()
		if target.Increment() != 0 {
			boundary = boundary.Add(time.Second)
		}
		timer := time.NewTimer(time.Until(boundary))
		select {
		case <-ctx.Done():
			timer.Stop()
			return context.Cause(ctx)
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func publishesWriteTime(name string) bool {
	switch name {
	case "insert", "delete", "update", "findAndModify", "findandmodify",
		"createUser", "updateUser", "dropUser", "dropAllUsersFromDatabase", "dropAllRolesFromDatabase", "createRole", "updateRole", "dropRole", "grantPrivilegesToRole", "revokePrivilegesFromRole", "grantRolesToRole", "revokeRolesFromRole", "grantRolesToUser", "revokeRolesFromUser",
		"create", "drop", "dropDatabase", "renameCollection", "collMod", "createIndexes", "dropIndexes":
		return true
	default:
		return false
	}
}

// operationReply adds the local applied timestamp before encoding a write
// response. Transaction statements must leave publication to commit.
func (h *Handler) operationReply(ctx context.Context, request, reply *types.Document) (*wire.OpMsg, error) {
	if !inTransaction(ctx) {
		r := retryFor(ctx)
		if r != nil && r.retried.Len() > 0 {
			if r.command == "findAndModify" {
				reply.Set("retriedStmtId", r.ids[0])
			} else {
				reply.Set("retriedStmtIds", &r.retried)
			}
		}
		if publishesWriteTime(request.Command()) && (r == nil || r.retried.Len() != len(r.ids)) {
			h.applied.publish(time.Now())
		}
		if ack, ok := ctx.Value(writeConcernKey{}).(writeAcknowledgment); ok {
			if ack.silent {
				return documentOpMsg(must.NotFail(types.NewDocument("ok", float64(1))))
			} else if ack.failure != nil {
				// A database drop waits for its collection drops before completing.
				if request.Command() == "dropDatabase" && reply.Has("dropped") {
					code := must.NotFail(ack.failure.Get("code")).(int32)
					msg := must.NotFail(ack.failure.Get("errmsg")).(string)
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(code), "dropDatabase failed waiting for collection drops to replicate: "+msg)
				}
				reply.Set("writeConcernError", ack.failure)
			}
		}
		if request.Has("lsid") {
			if stamp := h.applied.current(); stamp != 0 {
				reply.Set("operationTime", stamp)
			}
		}
	}
	// Account for retry, write concern and session fields before encoding.
	if reply.Has("writeErrors") || reply.Has("upserted") {
		if err := fitWriteReply(reply, h.MaxBsonObjectSizeBytes); err != nil {
			return nil, err
		}
	}
	return documentOpMsg(reply)
}

type causalDeadlineKey struct{}

// cursorExecutionLimit charges the causal wait against the first batch.
// TimeBudget then suspends the remaining execution budget between batches.
func cursorExecutionLimit(ctx context.Context, ms int64) time.Duration {
	limit := time.Duration(ms) * time.Millisecond
	if deadline, ok := ctx.Value(causalDeadlineKey{}).(time.Time); ok && limit > 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return -1 // zero would disable the budget
		}
		return min(limit, remaining)
	}
	return limit
}

// causalRead waits outside the mutation gate so a concurrent writer can
// satisfy the requested time. A local write already published its storage
// changes before exposing its timestamp, even if a later transaction is open.
func (h *Handler) causalRead(ctx context.Context, msg *wire.OpMsg, header *wirebson.Document, name string, next func(context.Context, *wire.OpMsg) (*wire.OpMsg, error)) (*wire.OpMsg, error) {
	concern := header.Get("readConcern")
	if _, null := concern.(wirebson.NullType); null && name != "distinct" {
		return next(ctx, msg)
	}
	raw, ok := concern.(wirebson.AnyDocument)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "readConcern must be an object")
	}
	rc, err := bson.ToDocument(raw)
	if err != nil {
		return nil, err
	}
	if err := validateReadConcern(rc, false, name); err != nil {
		return nil, err
	}
	value, _ := rc.Get("afterClusterTime")
	target, ok := value.(types.Timestamp)
	if !ok {
		return next(ctx, msg)
	}
	request := ctx
	var limit int64
	if v := header.Get("maxTimeMS"); v != nil {
		limit, err = handlerparams.GetValidatedNumberParamWithMinValue(name, "maxTimeMS", v, 0)
		if err != nil {
			return nil, err
		}
		if limit > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(limit)*time.Millisecond)
			defer cancel()
		}
	}
	if err := h.checkClusterTime(target); err != nil {
		return nil, err
	}
	if h.ReplSetName == "" {
		err = h.applied.wait(ctx, target)
	}
	if err == nil && h.applied.current() < target {
		// An idle clock tick may have raced an unfinished write. Cross the
		// gate once, without holding it during cursor execution.
		var release func()
		release, err = h.lockMutation(ctx)
		if err == nil {
			if h.applied.current() < target {
				h.applied.publishAt(max(target, types.NewTimestamp(time.Now(), 1)))
			}
			release()
		}
	}
	var reply *wire.OpMsg
	if err == nil {
		if limit > 0 && (name == "find" || name == "aggregate") {
			// A cursor can outlive this request. Preserve the operation context
			// and transfer the deadline to its cumulative budget instead.
			deadline, _ := ctx.Deadline()
			ctx = context.WithValue(request, causalDeadlineKey{}, deadline)
		}
		reply, err = next(ctx, msg)
	}
	if limit > 0 && errors.Is(err, context.DeadlineExceeded) {
		return nil, maxTimeMSExpiredError(name)
	}
	return reply, err
}
