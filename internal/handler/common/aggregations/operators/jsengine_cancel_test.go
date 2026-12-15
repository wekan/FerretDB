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

	"github.com/dop251/goja"
	"github.com/stretchr/testify/require"
)

func TestInterruptJavaScriptRuntime(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vm := goja.New()
	require.NoError(t, vm.Set("cancelOperation", cancel))

	stop := InterruptJavaScript(ctx, vm)
	_, err := vm.RunString(`cancelOperation();
  const end = Date.now() + 1000;
  while (Date.now() < end) {}
 `)
	stop()
	require.ErrorIs(t, err, context.Canceled)

	value, err := vm.RunString("40 + 2")
	require.NoError(t, err)
	require.EqualValues(t, 42, value.ToInteger())
}
