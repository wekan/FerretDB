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

// Package conninfo provides access to connection-specific information.
package conninfo

import (
	"context"
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/xdg-go/scram"
)

// contextKey is a named unexported type for the safe use of context.WithValue.
type contextKey struct{}

// Context key for WithConnInfo/Get.
var connInfoKey = contextKey{}

// ConnInfo represents client connection information.
type ConnInfo struct {
	// ID is stable for the lifetime of the connection.
	ID int32
	// the order of fields is weird to make the struct smaller due to alignment

	sc *scram.ServerConversation // protected by rw
	db string                    // protected by rw

	Local netip.AddrPort // invalid for Unix domain sockets
	Peer  netip.AddrPort // invalid for Unix domain sockets

	userID   string // protected by rw
	username string // protected by rw
	password string // protected by rw

	rw sync.RWMutex

	metadataRecv bool // protected by rw

	// If true, backend implementations should not perform authentication
	// by adding username and password to the connection string.
	// It is set to true for background connections (such us capped collections cleanup)
	// and by the new authentication.
	// See where it is used for more details.
	bypassBackendAuth bool // protected by rw
}

var nextConnectionID atomic.Int32

// New returns a new ConnInfo.
func New() *ConnInfo {
	return &ConnInfo{ID: nextConnectionID.Add(1)}
}

// Username returns stored username.
func (connInfo *ConnInfo) Username() string {
	connInfo.rw.RLock()
	defer connInfo.rw.RUnlock()

	return connInfo.username
}

// Principal identifies an account without carrying its credentials.
// Local SCRAM users receive a new UserID when their account is recreated.
type Principal struct {
	Username, AuthDB, UserID string
}

// Principal snapshots the identity and authentication state under one lock.
func (c *ConnInfo) Principal() (Principal, *scram.ServerConversation) {
	c.rw.RLock()
	defer c.rw.RUnlock()
	if c.username == "" {
		return Principal{}, c.sc
	}
	return Principal{Username: c.username, AuthDB: c.db, UserID: c.userID}, c.sc
}

// Auth returns stored username, password (for PLAIN mechanism), SCRAM server conversation (if any) and user's authentication db.
func (connInfo *ConnInfo) Auth() (username, password string, sc *scram.ServerConversation, db string) {
	connInfo.rw.RLock()
	defer connInfo.rw.RUnlock()

	return connInfo.username, connInfo.password, connInfo.sc, connInfo.db
}

// SetAuth stores username, password (for PLAIN mechanism), SCRAM server conversation (if any) and user's authentication db.
func (connInfo *ConnInfo) SetAuth(username, password string, sc *scram.ServerConversation, db string) {
	connInfo.rw.Lock()
	defer connInfo.rw.Unlock()

	connInfo.userID = ""
	connInfo.username = username
	connInfo.password = password
	connInfo.sc = sc
	connInfo.db = db
}

// MetadataRecv returns whatever client metadata was received already.
func (connInfo *ConnInfo) MetadataRecv() bool {
	connInfo.rw.RLock()
	defer connInfo.rw.RUnlock()

	return connInfo.metadataRecv
}

// SetMetadataRecv marks client metadata as received.
func (connInfo *ConnInfo) SetMetadataRecv() {
	connInfo.rw.Lock()
	defer connInfo.rw.Unlock()

	connInfo.metadataRecv = true
}

// SetBypassBackendAuth marks the connection as not requiring backend authentication.
func (connInfo *ConnInfo) SetBypassBackendAuth() {
	connInfo.rw.Lock()
	defer connInfo.rw.Unlock()

	connInfo.bypassBackendAuth = true
}

// BypassBackendAuth returns whether the connection requires backend authentication.
func (connInfo *ConnInfo) BypassBackendAuth() bool {
	connInfo.rw.RLock()
	defer connInfo.rw.RUnlock()

	return connInfo.bypassBackendAuth
}

// Ctx returns a derived context with the given ConnInfo.
func Ctx(ctx context.Context, connInfo *ConnInfo) context.Context {
	return context.WithValue(ctx, connInfoKey, connInfo)
}

// Get returns the ConnInfo value stored in ctx.
func Get(ctx context.Context) *ConnInfo {
	value := ctx.Value(connInfoKey)
	if value == nil {
		panic("connInfo is not set in context")
	}

	connInfo, ok := value.(*ConnInfo)
	if !ok {
		panic("connInfo is set in context with wrong value type")
	}

	if connInfo == nil {
		panic("connInfo is set in context with nil value")
	}

	return connInfo
}

// SetUserID pins the catalog identity that supplied SCRAM credentials.
func (c *ConnInfo) SetUserID(id string) { c.rw.Lock(); defer c.rw.Unlock(); c.userID = id }

// UserID distinguishes a recreated account from an existing connection.
func (c *ConnInfo) UserID() string { c.rw.RLock(); defer c.rw.RUnlock(); return c.userID }
