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

// Package operators provides aggregation operators.
// Operators are used in aggregation stages to filter and model data.
// This package contains all operators apart from the accumulation operators,
// which are stored and described in accumulators package.
//
// Accumulators that can be used outside of accumulation with different behaviour (like `$sum`),
// should be stored in both operators and accumulators packages.
package operators

import (
	"context"
	"crypto/fips140"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/cespare/xxhash/v2"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// hashExpression computes a digest of a string or the raw bytes of BSON binary data.
type hashExpression struct {
	input, algorithm any
	hexadecimal      bool
}

func newHashExpression(name string, validate func(any) error) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
				fmt.Sprintf("%s expects an object of named arguments but found: %s", name, handlerparams.AliasFromType(args[0])))
		}
		for _, key := range spec.Keys() {
			if key != "input" && key != "algorithm" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, name+" found an unknown argument: "+key)
			}
			if validate != nil {
				arg, err := spec.Get(key)
				if err != nil {
					return nil, err
				}
				if err := validate(arg); err != nil {
					return nil, err
				}
			}
		}
		input, err := spec.Get("input")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Missing 'input' parameter to "+name)
		}
		algorithm, err := spec.Get("algorithm")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Missing 'algorithm' parameter to "+name)
		}
		return &hashExpression{input: input, algorithm: algorithm, hexadecimal: name == "$hexHash"}, nil
	}
}

// Process implements Operator.
func (o *hashExpression) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *hashExpression) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(input) {
		return types.Null, nil
	}

	var data []byte
	switch v := input.(type) {
	case string:
		if utf8.ValidString(v) {
			data = []byte(v)
			break
		}
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10754000),
			"$hash requires that 'input' be a valid UTF-8 string or binData, found: string")
	case types.Binary:
		data = v.B
	default:
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10754000),
			"$hash requires that 'input' be a valid UTF-8 string or binData, found: "+setOperandType(input)+" with value "+expressionDiagnostic(input))
	}

	value, err := EvaluateExpressionPreservingMissingContext(ctx, o.algorithm, doc)
	if err != nil {
		return nil, err
	}
	algorithm, ok := value.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10754001),
			"$hash requires that 'algorithm' be a string, found: "+setOperandType(value)+" with value "+expressionDiagnostic(value))
	}
	var digest []byte
	switch algorithm {
	case "md5":
		if fips140.Enabled() {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10754003),
				"The md5 algorithm for $hash is disabled while in FIPS mode")
		}
		sum := md5.Sum(data)
		digest = sum[:]
	case "sha256":
		sum := sha256.Sum256(data)
		digest = sum[:]
	case "xxh64":
		var sum [8]byte
		binary.BigEndian.PutUint64(sum[:], xxhash.Sum64(data))
		digest = sum[:]
	default:
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10754002),
			"Currently, the only supported algorithms for $hash are 'md5', 'sha256' and 'xxh64', found: "+algorithm)
	}
	if o.hexadecimal {
		return strings.ToUpper(hex.EncodeToString(digest)), nil
	}
	return types.Binary{Subtype: types.BinaryGeneric, B: digest}, nil
}
