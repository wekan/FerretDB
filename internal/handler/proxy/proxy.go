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

// Package proxy sends requests to another wire protocol compatible service.
package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/tlsutil"
)

// Router "handles" messages by sending them to another wire protocol compatible service.
type Router struct {
	documentDBVersion DocumentDBVersion
	conn              net.Conn
	bufr              *bufio.Reader
	bufw              *bufio.Writer
}

// New creates a new Router for a service with given address.
func New(ctx context.Context, addr, certFile, keyFile, caFile string, documentDBVersion DocumentDBVersion) (*Router, error) {
	var conn net.Conn
	var err error

	if certFile != "" || keyFile != "" || caFile != "" {
		conn, err = dialTLS(ctx, addr, certFile, keyFile, caFile)
	} else {
		conn, err = new(net.Dialer).DialContext(ctx, "tcp", addr)
	}

	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &Router{
		documentDBVersion: documentDBVersion,
		conn:              conn,
		bufr:              bufio.NewReader(conn),
		bufw:              bufio.NewWriter(conn),
	}, nil
}

// dialTLS connects to the given address using TLS.
func dialTLS(ctx context.Context, addr, certFile, keyFile, caFile string) (net.Conn, error) {
	config := &tls.Config{}
	if certFile != "" || keyFile != "" {
		var err error
		config, err = tlsutil.Config(certFile, keyFile, caFile)
		if err != nil {
			return nil, err
		}
	} else {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		config.RootCAs = x509.NewCertPool()
		if !config.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("proxy TLS CA file contains no certificates")
		}
	}

	dialer := &tls.Dialer{Config: config}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return conn, nil
}

// Close stops the handler.
func (r *Router) Close() {
	r.conn.Close()
}

// Route routes the message by sending it to another wire protocol compatible service.
func (r *Router) Route(ctx context.Context, header *wire.MsgHeader, body wire.MsgBody) (*wire.MsgHeader, wire.MsgBody, error) {
	msg, _ := body.(*wire.OpMsg)
	noReply := msg != nil && msg.Flags.FlagSet(wire.OpMsgMoreToCome)
	var createdIndexes []string
	var indexListing *documentDBIndexListing
	if r.documentDBVersion != 0 && msg != nil && !noReply {
		translated, names, err := rewriteDocumentDBSearchIndexes(msg, r.documentDBVersion)
		if err == nil && translated == msg {
			translated, indexListing, err = rewriteDocumentDBIndexListing(ctx, msg)
			if err == nil && translated == msg {
				translated, err = rewriteDocumentDBVector(msg, r.documentDBVersion)
			}
		}
		createdIndexes = names
		if err != nil {
			response := wire.MustOpMsg("ok", float64(0), "code", int32(2), "codeName", "BadValue", "errmsg", err.Error())
			return &wire.MsgHeader{OpCode: wire.OpCodeMsg, ResponseTo: header.RequestID,
				MessageLength: int32(wire.MsgHeaderLen + response.Size())}, response, nil
		}
		if translated != msg {
			updated := *header
			updated.MessageLength = int32(wire.MsgHeaderLen + translated.Size())
			header, body = &updated, translated
		}
	}
	deadline, _ := ctx.Deadline()
	if err := r.conn.SetDeadline(deadline); err != nil {
		return nil, nil, err
	}

	if err := wire.WriteMessage(r.bufw, header, body); err != nil {
		return nil, nil, err
	}

	if err := r.bufw.Flush(); err != nil {
		return nil, nil, err
	}
	if noReply {
		return nil, nil, nil
	}

	replyHeader, reply, err := r.ReadResponse()
	if err != nil {
		return nil, nil, err
	}
	if indexListing != nil {
		return r.documentDBIndexListingReply(ctx, header.RequestID, replyHeader, reply, indexListing)
	}
	return documentDBSearchIndexReply(replyHeader, reply, createdIndexes)
}

// ReadResponse reads the next frame from the upstream, including exhaust replies.
func (r *Router) ReadResponse() (*wire.MsgHeader, wire.MsgBody, error) {
	return wire.ReadMessage(r.bufr)
}
