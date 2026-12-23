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

package types

// IsTruthy reports whether value is truthy using MongoDB boolean semantics.
//
// Falsy values are false, null (and missing, which is resolved to null) and a
// numeric zero of any type; every other value is truthy.
func IsTruthy(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case nil, NullType, UndefinedType:
		return false
	case float64:
		return v != 0
	case int32:
		return v != 0
	case int64:
		return v != 0
	case Decimal128:
		coefficient, _, err := v.BigInt()
		return err != nil || coefficient.Sign() != 0
	default:
		return true
	}
}
