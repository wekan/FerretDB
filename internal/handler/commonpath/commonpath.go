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

// Package commonpath contains functions used for path.
package commonpath

import (
	"errors"
	"math"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// ArrayIndexMode controls how a numeric array path segment is resolved.
type ArrayIndexMode uint8

const (
	// ArrayIndexDefault uses an existing index before considering document fields.
	ArrayIndexDefault ArrayIndexMode = iota
	// ArrayIndexOnly uses canonical indexes exclusively for numeric segments.
	ArrayIndexOnly
	// ArrayIndexAndDocuments considers a canonical index and document fields.
	ArrayIndexAndDocuments
)

// FindValuesOpts sets options for FindValues.
type FindValuesOpts struct {
	// If FindArrayDocuments is true, it iterates the array to find documents that have path.
	// If FindArrayDocuments is false, it does not find documents from the array.
	// Using path `v.foo` and `v` is an array:
	//  - with FindArrayDocuments true, it finds values of `foo` of found documents;
	//  - with FindArrayDocuments false, it returns an empty array.
	// If `v` is not an array, FindArrayDocuments has no impact.
	FindArrayDocuments bool
	// If FindArrayIndex is true, it finds value at index of an array.
	// If FindArrayIndex is false, it does not find value at index of an array.
	// Using path `v.0` and `v` is an array:
	//  - with FindArrayIndex true, it finds 0-th index value of the array;
	//  - with FindArrayIndex false, it returns empty array.
	// If `v` is not an array, FindArrayIndex has no impact.
	FindArrayIndex bool
	ArrayIndexMode ArrayIndexMode
	// IncludeMissingAsNull retains missing fields in document branches and
	// paths blocked by scalar fields. Arrays with no traversable branches
	// contribute no values.
	IncludeMissingAsNull bool
	// IncludeLeafArrayElements adds the immediate elements of a terminal array
	// alongside its whole value. ArrayIndexAndDocuments keeps arrays selected
	// directly by index as whole values.
	IncludeLeafArrayElements bool
}

// FindValues returns values by path, looking up into arrays.
//
// It iterates path elements, at each path element it adds to next values to iterate:
//   - if it is a document and has path, it adds the document field value to next values;
//   - if it is an array, FindArrayIndex is true and finds value at index, it adds value to next values;
//   - if it is an array, FindArrayDocuments is true and documents in the array have path,
//     it adds field value of all documents that have path to next values.
//
// It returns next values after iterating path elements.
func FindValues(doc *types.Document, path types.Path, opts *FindValuesOpts) ([]any, error) {
	values, positional, err := findValues(doc, path, opts, false)
	return append(values, positional...), err
}

// FindValuesWithPositionalArrays returns arrays selected by a terminal
// explicit slot separately so a query can compare them as whole values.
func FindValuesWithPositionalArrays(doc *types.Document, path types.Path, opts *FindValuesOpts) ([]any, []any, error) {
	return findValues(doc, path, opts, true)
}

func findValues(doc *types.Document, path types.Path, opts *FindValuesOpts, separatePositional bool) ([]any, []any, error) {
	if opts == nil {
		opts = new(FindValuesOpts)
	}

	nextValues := []any{doc}
	var positionalArrays []any

	for i, e := range path.Slice() {
		leaf := i == path.Len()-1
		values := []any{}

		for _, next := range nextValues {
			switch next := next.(type) {
			case *types.Document:
				v, _ := next.Get(e)
				if v == nil {
					if !opts.IncludeMissingAsNull {
						continue
					}
					v = types.Null
				}

				values = append(values, v)

			case *types.Array:
				if opts.FindArrayIndex {
					if opts.ArrayIndexMode == ArrayIndexDefault {
						if res, err := findArrayIndex(next, e); err == nil {
							values = append(values, res)
							continue
						}
					} else if index, err := strconv.ParseUint(e, 10, 64); err == nil && strconv.FormatUint(index, 10) == e {
						if index <= math.MaxInt && index < uint64(next.Len()) {
							res, err := next.Get(int(index))
							if err != nil {
								return nil, nil, lazyerrors.Error(err)
							}
							if opts.ArrayIndexMode == ArrayIndexAndDocuments {
								switch res.(type) {
								case *types.Array:
									if leaf && (opts.IncludeLeafArrayElements || separatePositional) {
										positionalArrays = append(positionalArrays, res)
										break
									}
									values = append(values, res)
								case *types.Document:
									values = append(values, res)
								default:
									if leaf {
										values = append(values, res)
									}
								}
							} else {
								values = append(values, res)
							}
						}
						if opts.ArrayIndexMode == ArrayIndexOnly {
							continue
						}
					}
				}

				if opts.FindArrayDocuments {
					res, err := lookupArrayDocuments(next, e, opts.IncludeMissingAsNull)
					if err != nil {
						return nil, nil, lazyerrors.Error(err)
					}

					values = append(values, res...)
				}

			default:
				if opts.IncludeMissingAsNull {
					values = append(values, types.Null)
				}
			}
		}

		nextValues = values
	}

	if opts.IncludeLeafArrayElements {
		for _, value := range nextValues {
			if array, ok := value.(*types.Array); ok {
				for i := 0; i < array.Len(); i++ {
					element, err := array.Get(i)
					if err != nil {
						return nil, nil, lazyerrors.Error(err)
					}
					nextValues = append(nextValues, element)
				}
			}
		}
	}

	return nextValues, positionalArrays, nil
}

// findArrayIndex returns the value by valid array index.
//
// Error is returned if index is not a number or index does not exist in array.
func findArrayIndex(array *types.Array, index string) (any, error) {
	i, err := strconv.Atoi(index)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	v, err := array.Get(i)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return v, nil
}

// lookupArrayDocuments returns values for the given key in array's document.
//
// Non-document array elements are skipped. Missing document fields can contribute null.
func lookupArrayDocuments(array *types.Array, documentKey string, includeMissingAsNull bool) ([]any, error) {
	iter := array.Iterator()
	defer iter.Close()

	res := []any{}

	for {
		_, v, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		doc, ok := v.(*types.Document)
		if !ok {
			continue
		}

		if v, _ = doc.Get(documentKey); v != nil {
			res = append(res, v)
		} else if includeMissingAsNull {
			res = append(res, types.Null)
		}
	}

	return res, nil
}

// TraversesArray reports whether a path encounters an array at any component.
func TraversesArray(doc *types.Document, path []string) bool {
	for _, field := range path {
		value, _ := doc.Get(field)
		switch v := value.(type) {
		case *types.Document:
			doc = v
		case *types.Array:
			return true
		default:
			return false
		}
	}
	return false
}

// GeoIndexContainsDocument checks sparse membership for 2dsphere versions 2 and 3.
func GeoIndexContainsDocument(doc *types.Document, paths []types.Path) (bool, error) {
	for _, path := range paths {
		values, err := FindValues(doc, path, &FindValuesOpts{
			FindArrayDocuments: true, FindArrayIndex: true,
		})
		if err != nil {
			return false, err
		}
		for _, value := range values {
			switch value := value.(type) {
			case types.NullType:
				continue
			case *types.Array:
				if value.Len() == 0 {
					continue
				}
			}
			return true, nil
		}
	}
	return false, nil
}
