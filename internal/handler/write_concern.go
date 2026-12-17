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
	"math"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type writeConcernKey struct{}
type writeAcknowledgment struct {
	silent  bool
	failure *types.Document
}

func concernNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case types.Decimal128:
		f, _ := strconv.ParseFloat(n.String(), 64)
		return f, true
	default:
		return 0, false
	}
}

// prepareWriteConcern rejects malformed requests before mutation. A valid
// replica concern that this member cannot satisfy fails only after writing.
func (h *Handler) prepareWriteConcern(ctx context.Context, doc *types.Document) (context.Context, error) {
	if inTransaction(ctx) || !doc.Has("writeConcern") {
		return ctx, nil
	}
	raw, _ := doc.Get("writeConcern")
	wc, ok := raw.(*types.Document)
	fail := func(code handlererrors.ErrorCode, msg string) (context.Context, error) {
		return nil, handlererrors.NewCommandErrorMsg(code, msg)
	}
	if !ok {
		return fail(handlererrors.ErrTypeMismatch, "writeConcern must be an object")
	}
	if key, dup := wc.FindDuplicateKey(); dup {
		return fail(40413, "Duplicate writeConcern field: "+key)
	}
	transaction := doc.Has("autocommit")
	finish := doc.Command() == "commitTransaction" || doc.Command() == "abortTransaction"
	var journal, syncDisk, explicitSync bool
	var timeout int64
	var w any = "majority"
	var code handlererrors.ErrorCode
	var message string
	provenance := "implicitDefault"
	for _, key := range wc.Keys() {
		v, _ := wc.Get(key)
		switch key {
		case "w":
			provenance = "clientSupplied"
			if v == types.Null {
				v = ""
			}
			switch mode := v.(type) {
			case string:
				w = mode
				if mode != "majority" {
					if h.ReplSetName == "" && !transaction {
						return fail(handlererrors.ErrBadValue, "Standalone servers cannot use custom write concern modes")
					}
					code, message = handlererrors.ErrUnknownReplWriteConcern, "No write concern mode named '"+mode+"' found in replica set configuration"
				}
			case *types.Document:
				if mode.Len() == 0 {
					return fail(handlererrors.ErrFailedToParse, "Tagged write concern requires tags")
				}
				for _, tag := range mode.Keys() {
					count, _ := mode.Get(tag)
					if _, ok := concernNumber(count); !ok {
						return fail(handlererrors.ErrFailedToParse, "Write concern tags must have numeric values")
					}
				}
				w = mode
				if h.ReplSetName != "" || transaction {
					code, message = handlererrors.ErrNoSuchKey, "No replica set tag key "+mode.Keys()[0]+" in config"
				}
			default:
				n, numeric := concernNumber(v)
				n = math.Trunc(n)
				if !numeric || math.IsNaN(n) || n < 0 || n > 50 {
					return fail(handlererrors.ErrFailedToParse, "w must be a mode, tag document or number from 0 to 50")
				}
				w = int32(n)
				if n > 1 {
					if h.ReplSetName == "" && !transaction {
						return fail(handlererrors.ErrBadValue, "cannot use 'w' > 1 when a host is not replicated")
					}
					code, message = handlererrors.ErrUnsatisfiableWriteConcern, "Not enough data-bearing nodes"
				}
			}
		case "j", "fsync":
			if v == types.Null {
				continue
			}
			explicitSync = true
			enabled, ok := v.(bool)
			if !ok {
				n, numeric := concernNumber(v)
				if !numeric {
					return fail(handlererrors.ErrTypeMismatch, "Expected boolean or numeric writeConcern."+key)
				}
				enabled = n != 0
			}
			if key == "j" {
				journal = enabled
			} else {
				syncDisk = enabled
			}
		case "wtimeout":
			if n, numeric := concernNumber(v); numeric && !math.IsNaN(n) && n >= math.MinInt64 && n < 1<<63 {
				timeout = int64(n)
			}
		case "provenance":
			if v == types.Null {
				continue
			}
			source, ok := v.(string)
			if !ok {
				return fail(handlererrors.ErrTypeMismatch, "writeConcern.provenance must be a string")
			}
			switch source {
			case "clientSupplied", "implicitDefault", "customDefault", "getLastErrorDefaults":
			default:
				return fail(handlererrors.ErrBadValue, "Invalid writeConcern provenance")
			}
		default:
			return fail(handlererrors.ErrFailedToParseInput, "Unknown writeConcern option: "+key)
		}
	}
	if journal && syncDisk {
		return fail(handlererrors.ErrFailedToParse, "fsync and j options cannot be used together")
	}
	if transaction {
		if !finish {
			if wc.Has("w") || explicitSync || timeout != 0 {
				return fail(handlererrors.ErrInvalidOptions, "writeConcern is not allowed within a multi-statement transaction")
			}
			return ctx, nil
		}
		if h.ReplSetName == "" && code != 0 {
			return nil, unsupportedTransaction("Requested write concern requires a replica set")
		}
		// The session checks these flags before committing storage. Numeric
		// journal and fsync options must enforce the same durability as true.
		if journal {
			wc.Set("j", true)
		}
		if syncDisk {
			wc.Set("fsync", true)
		}
	}
	// An aggregate with w:0 still returns a cursor unless OP_MSG sets moreToCome.
	ack := writeAcknowledgment{silent: w == int32(0) && doc.Command() != "aggregate"}
	if timeout < 0 && h.ReplSetName != "" && code == 0 && w != int32(0) {
		code, message = handlererrors.ErrWriteConcernFailed, "waiting for replication timed out"
	}
	if code != 0 {
		effective := must.NotFail(types.NewDocument("w", w, "wtimeout", timeout, "provenance", provenance))
		if journal {
			effective.Set("j", true)
		}
		if syncDisk {
			effective.Set("fsync", true)
		}
		info := must.NotFail(types.NewDocument("writeConcern", effective))
		if code == handlererrors.ErrWriteConcernFailed {
			info.Set("wtimeout", true)
		}
		ack.failure = must.NotFail(types.NewDocument("code", int32(code), "codeName", code.WireName(), "errmsg", message, "errInfo", info))
	}
	return context.WithValue(ctx, writeConcernKey{}, ack), nil
}
