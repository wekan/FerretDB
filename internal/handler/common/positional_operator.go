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
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

func getPositionalProjection(arr *types.Array, index int) (*types.Array, error) {
	if index < 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadPositionalProjection,
			"Executor error during find command :: caused by :: positional operator '.$' couldn't find a matching element in the array",
			"projection")
	}
	element, err := arr.Get(index)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrElementMismatchPositionalProjection,
			"Executor error during find command :: caused by :: positional operator '.$' element mismatch",
			"projection")
	}
	return types.NewArray(element)
}
