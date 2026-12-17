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

package common

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type regexFilterContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *regexFilterContext) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRegexFilterCancellation(t *testing.T) {
	t.Parallel()
	obj := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	text := strings.Repeat("a", 4096) + "b"
	doc := obj("s", text, "items", arr(obj("s", text)), "values", arr(text))
	re := types.Regex{Pattern: "a+b"}
	for name, filter := range map[string]*types.Document{
		"direct":    obj("s", re),
		"regex":     obj("s", obj("$regex", re.Pattern)),
		"not":       obj("s", obj("$not", re)),
		"in":        obj("s", obj("$in", arr(re))),
		"all":       obj("values", obj("$all", arr(re))),
		"elemMatch": obj("items", obj("$elemMatch", obj("s", re))),
		"dotted":    obj("items.s", obj("$regex", re.Pattern)),
		"expr":      obj("$expr", obj("$regexMatch", obj("input", "$s", "regex", re.Pattern))),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := FilterDocumentContext(&regexFilterContext{Context: ctx, cancel: cancel, checks: 32}, doc, filter)
			require.ErrorIs(t, err, context.Canceled)
			matched, err := FilterDocument(doc, filter)
			require.NoError(t, err)
			require.Equal(t, name != "not", matched)
		})
	}
}
