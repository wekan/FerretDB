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

package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestRegexBacktrackingMatchLimit(t *testing.T) {
	t.Parallel()
	compiled, err := (types.Regex{Pattern: `(*LIMIT_MATCH=1)^(a+)+b$`}).Compile()
	require.NoError(t, err)
	_, err = compiled.MatchString("aaaaab")
	require.ErrorContains(t, err, "match limit")
	_, err = compiled.FindStringSubmatchIndex("aaaaab")
	require.ErrorContains(t, err, "match limit")
}
