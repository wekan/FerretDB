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

package operators

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestNestedOperandCancellation(t *testing.T) {
	t.Parallel()
	object := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	array := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	doc := object("end", int32(512))
	seq := object("$range", array(int32(0), "$end"))
	n := object("$size", seq)
	text := object("$toString", n)
	year := object("$dateFromParts", object("year", n))
	for name, arg := range map[string]any{
		"$add": array(int32(1), n), "$subtract": array(n, int32(1)), "$multiply": array(n, int32(2)),
		"$divide": array(int32(1), n), "$mod": array(n, int32(2)),
		"$round": n, "$abs": n, "$pow": array(n, int32(2)), "$log": array(n, int32(2)),
		"$atan2": array(int32(1), n), "$bitAnd": array(n, int32(3)), "$bitNot": n,
		"$sum": seq, "$avg": seq, "$stdDevPop": seq, "$min": seq, "$max": seq,
		"$allElementsTrue": array(seq), "$anyElementTrue": array(seq),
		"$isNumber": n, "$type": n, "$toHashedIndexKey": n,
		"$binarySize": text, "$bsonSize": object("value", n),
		"$getField":       object("field", "value", "input", object("value", n)),
		"$setField":       object("field", "value", "input", object(), "value", n),
		"$serializeEJSON": object("input", n),
		"$year":           year, "$dateToString": object("date", year),
		"$dateFromString": object("dateString", object("$concat", "invalid"), "onError", n),
		"$dateAdd":        object("startDate", year, "unit", "day", "amount", int32(1)),
		"$dateDiff":       object("startDate", year, "endDate", year, "unit", "day"),
		"$dateTrunc":      object("date", year, "unit", "year"),
		"$dateToParts":    object("date", year),
		"$concat":         array("test", text), "$toUpper": text, "$strLenCP": text,
		"$split": array(text, "1"), "$trim": object("input", text),
		"$replaceAll":       object("input", text, "find", "1", "replacement", "x"),
		"$regexMatch":       object("input", "512", "regex", text),
		"$similarityCosine": array(seq, seq),
	} {
		t.Run(name, func(t *testing.T) {
			expression := object(name, arg)
			_, err := EvaluateExpression(expression, doc)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scan := &scanCancelContext{Context: ctx, cancel: cancel, remaining: 32}
			_, err = EvaluateExpressionContext(scan, expression, doc)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}
