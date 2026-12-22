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
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

type meta struct{ keyword string }

func newMeta(args ...any) (Operator, error) {
	switch {
	case len(args) != 1:
		return nil, newOperatorError(ErrArgsInvalidLen, "$meta", "$meta expects one metadata keyword")
	case args[0] == "searchScore", args[0] == "vectorSearchScore", args[0] == "score", args[0] == "scoreDetails", args[0] == "textScore":
		return &meta{keyword: args[0].(string)}, nil
	default:
		return nil, newOperatorError(ErrNotImplemented, "$meta", "Supported aggregation metadata is searchScore, vectorSearchScore, score, scoreDetails, and textScore")
	}
}

func (o *meta) Process(doc *types.Document) (any, error) {
	// Group keys and $expr are validated before an input document exists.
	// Only a real document can establish whether the metadata is available.
	if doc == nil {
		return types.Null, nil
	}
	switch o.keyword {
	case "searchScore":
		if score, meta := doc.SearchMetadata(); meta != nil {
			return score, nil
		}
	case "textScore":
		if score, ok := doc.TextScore(); ok {
			return score, nil
		}
	case "score":
		if score, ok := doc.Score(); ok {
			return score, nil
		}
	case "scoreDetails":
		if details := doc.ScoreDetails(); details != nil {
			return details.DeepCopy(), nil
		}
	default:
		if score, ok := doc.VectorSearchScore(); ok {
			return score, nil
		}
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			"vectorSearchScore metadata requires results from $vectorSearch", "$meta")
	}

	return nil, handlererrors.NewCommandErrorMsg(40218, "query requires "+o.keyword+" metadata, but it is not available")
}
