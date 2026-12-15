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

package backends

// SupportsHashedIndexes reports whether the backend builds hashed indexes.
func SupportsHashedIndexes(c Collection) bool {
	supported, ok := c.(interface{ SupportsHashedIndexes() bool })
	return ok && supported.SupportsHashedIndexes()
}

func (cc *collectionContract) SupportsHashedIndexes() bool {
	return SupportsHashedIndexes(cc.c)
}
