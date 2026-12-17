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

package handlererrors

import (
	"errors"
	"fmt"

	"github.com/FerretDB/wire/wirebson"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ValidationFailure carries BSON diagnostics separately from the public error message.
type ValidationFailure struct {
	Info *types.Document
}

func (e *ValidationFailure) Error() string { return "Document failed validation" }

// CommandError represents wire protocol command error.
type CommandError struct {
	// the order of fields is weird to make the struct smaller due to alignment

	err               error
	info              *ErrInfo
	writeConcernError *wirebson.Document
	code              ErrorCode
	transactionLabel  string
}

// NewTransientNoSuchTransactionError permits retry after rollback or a missing statement context.
func NewTransientNoSuchTransactionError(err error) error {
	return &CommandError{code: ErrNoSuchTransaction, err: err, transactionLabel: "TransientTransactionError"}
}

// NewWriteConflictError permits a retry from the beginning of a transaction.
func NewWriteConflictError(err error) error {
	return &CommandError{code: ErrWriteConflict, err: err, transactionLabel: "TransientTransactionError"}
}

// NewUnknownCommitError lets drivers retry commit and add UnknownTransactionCommitResult.
func NewUnknownCommitError(err error) error {
	return &CommandError{code: ErrHostUnreachable, err: err, transactionLabel: "RetryableWriteError"}
}

// There should not be NewCommandError function variant that accepts printf-like format specifiers.
// Let the caller do safe formatting.

// NewCommandError creates a new wire protocol error.
//
// Code shouldn't be zero, err can't be nil.
func NewCommandError(code ErrorCode, err error) error {
	if err == nil {
		panic("err is nil")
	}

	return &CommandError{
		code: code,
		err:  err,
	}
}

// NewCommandErrorMsg is variant for NewCommandError with error string.
//
// Code shouldn't be zero, err can't be empty.
func NewCommandErrorMsg(code ErrorCode, msg string) error {
	return NewCommandError(code, errors.New(msg))
}

// NewCommandErrorMsgWithArgument creates a new wire protocol error with an argument that caused the error.
func NewCommandErrorMsgWithArgument(code ErrorCode, msg string, argument string) error {
	return &CommandError{
		code: code,
		err:  errors.New(msg),
		info: &ErrInfo{
			Argument: argument,
		},
	}
}

// Err returns original error.
//
// It is not called Unwrap to prevent unwrapping by errors.Is and errors.As.
// CommandError should not be unwrappable.
func (e *CommandError) Err() error {
	return e.err
}

// Code returns error code.
func (e *CommandError) Code() ErrorCode {
	return e.code
}

// Error implements error interface.
func (e *CommandError) Error() string {
	return fmt.Sprintf("%[1]s (%[1]d): %[2]v", e.code, e.err)
}

// WithWriteConcernError preserves the primary command failure and includes
// the independent acknowledgment failure for a write pipeline.
func (e CommandError) WithWriteConcernError(failure *wirebson.Document) *CommandError {
	e.writeConcernError = failure
	return &e
}

// Document implements ProtoErr interface.
func (e *CommandError) Document() *wirebson.Document {
	d := must.NotFail(wirebson.NewDocument(
		"ok", float64(0),
		"errmsg", e.err.Error(),
	))

	if e.code != errUnset {
		must.NoError(d.Add("code", int32(e.code)))
		must.NoError(d.Add("codeName", e.code.WireName()))
	}

	if failure, ok := e.err.(*ValidationFailure); ok {
		must.NoError(d.Add("errInfo", must.NotFail(bson.FromDocument(failure.Info))))
	}
	if e.writeConcernError != nil {
		must.NoError(d.Add("writeConcernError", e.writeConcernError))
	}
	if e.transactionLabel != "" {
		labels := must.NotFail(wirebson.NewArray(e.transactionLabel))
		must.NoError(d.Add("errorLabels", labels))
	} else if e.code == ErrChangeStreamFatal || e.code == ErrChangeStreamHistoryLost {
		labels := must.NotFail(wirebson.NewArray("NonResumableChangeStreamError"))
		must.NoError(d.Add("errorLabels", labels))
	}

	return d
}

// Info implements ProtoErr interface.
func (e *CommandError) Info() *ErrInfo {
	return e.info
}

// check interfaces
var (
	_ ProtoErr = (*CommandError)(nil)
)
