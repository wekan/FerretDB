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

package pool

import (
	"database/sql/driver"
	"errors"

	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
)

// PartialIndexFilter evaluates a BSON partial index predicate. Keep the SQL
// function name used in existing time-series TTL index definitions.
const PartialIndexFilter = "ferret_timeseries_ttl_filter"

// CollatedPartialIndexFilter uses the unique key locale for membership comparisons.
const CollatedPartialIndexFilter = "ferret_collated_partial_filter_v1"

func partialIndexFilter(args ...driver.Value) (driver.Value, error) {
	document, validDocument := args[0].(string)
	filter, validFilter := args[1].(string)
	if !validDocument || !validFilter {
		return nil, errors.New("partial index filter requires two SJSON documents")
	}
	doc, err := sjson.Unmarshal([]byte(document))
	if err != nil {
		return nil, err
	}
	predicate, err := sjson.Unmarshal([]byte(filter))
	if err != nil {
		return nil, err
	}
	var matches bool
	if len(args) == 3 && common.FilterUsesStringComparison(predicate) {
		raw, ok := args[2].(string)
		if !ok {
			return nil, errors.New("missing partial index collation")
		}
		c, parseErr := IndexCollator(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		matches, err = indexcollation.MatchFilter(doc, predicate, c.Transform())
	} else {
		matches, err = common.FilterDocument(doc, predicate)
	}
	if err != nil {
		return nil, err
	}
	if matches {
		return int64(1), nil
	}
	return int64(0), nil
}
