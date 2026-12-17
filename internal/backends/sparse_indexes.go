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

// SupportsSparseIndexes reports whether the backend builds ordinary sparse indexes.
func SupportsSparseIndexes(c Collection) bool {
	supported, ok := c.(interface{ SupportsSparseIndexes() bool })
	return ok && supported.SupportsSparseIndexes()
}

// SupportsSparseIndexes delegates sparse index capability to the collection.
func (cc *collectionContract) SupportsSparseIndexes() bool {
	return SupportsSparseIndexes(cc.c)
}

// SupportsCollatedSparseIndexes reports whether the backend builds sparse indexes with locale-aware uniqueness.
func SupportsCollatedSparseIndexes(c Collection) bool {
	supported, ok := c.(interface{ SupportsCollatedSparseIndexes() bool })
	return ok && supported.SupportsCollatedSparseIndexes()
}

// SupportsCollatedSparseIndexes delegates collated sparse index capability to the collection.
func (cc *collectionContract) SupportsCollatedSparseIndexes() bool {
	return SupportsCollatedSparseIndexes(cc.c)
}
