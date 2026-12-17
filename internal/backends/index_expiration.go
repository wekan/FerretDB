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
