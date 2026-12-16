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

package indexbounds

import (
	"errors"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// ValidationPaths selects ordinary compound and numeric paths that require checking.
func ValidationPaths(index backends.IndexInfo) [][]string {
	if index.PartialFilterExpression != nil || len(index.Key) == 0 {
		return nil
	}
	paths := make([][]string, len(index.Key))
	check := len(paths) > 1
	for i, key := range index.Key {
		if key.Hashed || key.Plane2D || key.Sphere2D || key.Text {
			return nil
		}
		paths[i] = strings.Split(key.Field, ".")
		if !check {
			for _, part := range paths[i][1:] {
				if _, ok := backends.NumericIndexPosition(part); ok {
					check = true
					break
				}
			}
		}
	}
	if !check {
		return nil
	}
	return paths
}

// ValidateDocument checks the key branches and returns a MongoDB command error on invalid data.
func ValidateDocument(doc *types.Document, paths [][]string) error {
	err := ValidateCompoundPaths(doc, paths)
	switch {
	case errors.Is(err, backends.ErrParallelIndexArrays):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotIndexParallelArrays, err.Error())
	case errors.Is(err, backends.ErrIndexBoundsAmbiguousPath):
		return handlererrors.NewCommandErrorMsg(16746, err.Error())
	default:
		return err
	}
}
