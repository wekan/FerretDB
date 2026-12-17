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

	"github.com/FerretDB/FerretDB/internal/types"
)

// ErrIndexExpirationUnsupported indicates that the backend cannot modify index expiration.
var ErrIndexExpirationUnsupported = errors.New("index expiration modification is unavailable")

// IndexExpiration identifies an existing index and its new TTL in seconds.
type IndexExpiration struct {
	Name    string
	Key     []IndexKeyPair
	Seconds int32
	// Companion options must commit in the same transaction as the TTL.
	Validation ValidationOptions
	Images     *bool
}

// SetIndexExpiration changes an index TTL and returns its previous value, if set.
func SetIndexExpiration(ctx context.Context, c Collection, expiration IndexExpiration) (*int32, error) {
	backend, ok := c.(interface {
		SetIndexExpiration(context.Context, IndexExpiration) (*int32, error)
	})
	if !ok {
		return nil, ErrIndexExpirationUnsupported
	}
	return backend.SetIndexExpiration(ctx, expiration)
}

// SetIndexExpiration delegates the operation to the wrapped backend.
func (cc *collectionContract) SetIndexExpiration(ctx context.Context, expiration IndexExpiration) (*int32, error) {
	return SetIndexExpiration(ctx, cc.c, expiration)
}

// IndexModification combines visibility, uniqueness, TTL and collection options atomically.
type IndexModification struct {
	IndexExpiration
	SetExpiration bool
	PrepareUnique *bool
	Unique        bool
	DryRun        bool
	Hidden        *bool
}

// PreviousIndexOptions reports changed index options and conflicts during conversion.
type PreviousIndexOptions struct {
	Expiration          *int32
	PrepareUnique       *bool
	Unique              bool
	Violations          *types.Array
	ViolationsTruncated bool
	Hidden              *bool
}

// ErrIndexVisibilityUnsupported indicates that visibility edits are unavailable.
var ErrIndexVisibilityUnsupported = errors.New("index visibility modification is unavailable")

// ErrUniqueConversionUnsupported indicates a missing uniqueness conversion capability.
var ErrUniqueConversionUnsupported = errors.New("unique index conversion is unavailable")

// ModifyIndex delegates TTL-only changes to backends without visibility support.
func ModifyIndex(ctx context.Context, c Collection, change IndexModification) (*PreviousIndexOptions, error) {
	if change.PrepareUnique != nil || change.Unique {
		if cc, ok := c.(*collectionContract); ok {
			return ModifyIndex(ctx, cc.c, change)
		}
		if backend, ok := c.(interface {
			ModifyUniqueIndex(context.Context, IndexModification) (*PreviousIndexOptions, error)
		}); ok {
			return backend.ModifyUniqueIndex(ctx, change)
		}
		return nil, ErrUniqueConversionUnsupported
	}
	if change.Hidden == nil {
		old, err := SetIndexExpiration(ctx, c, change.IndexExpiration)
		return &PreviousIndexOptions{Expiration: old}, err
	}
	if cc, ok := c.(*collectionContract); ok {
		return ModifyIndex(ctx, cc.c, change)
	}
	if backend, ok := c.(interface {
		ModifyIndex(context.Context, IndexModification) (*PreviousIndexOptions, error)
	}); ok {
		return backend.ModifyIndex(ctx, change)
	}
	return nil, ErrIndexVisibilityUnsupported
}
