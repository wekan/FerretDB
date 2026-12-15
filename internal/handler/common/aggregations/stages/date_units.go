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

package stages

import (
	"math/big"
	"time"
)

var utcDateUnitMillis = map[string]int64{
	"millisecond": 1, "second": 1_000, "minute": 60_000, "hour": 3_600_000,
	"day": 86_400_000, "week": 604_800_000,
}

var utcDateUnitMonths = map[string]int64{"month": 1, "quarter": 3, "year": 12}

// addUTCDateUnits adds signed units and clamps calendar months to their last day.
// A boundary outside the BSON date domain returns nil.
func addUTCDateUnits(date time.Time, amount int64, unit string) any {
	if unitMillis := utcDateUnitMillis[unit]; unitMillis != 0 {
		delta := new(big.Int).Mul(big.NewInt(amount), big.NewInt(unitMillis))
		delta.Add(delta, big.NewInt(date.UnixMilli()))
		if !delta.IsInt64() {
			return nil
		}
		return time.UnixMilli(delta.Int64()).UTC()
	}

	unitMonths := utcDateUnitMonths[unit]
	// BSON dates span fewer than 8 billion months in either direction.
	if amount < -8_000_000_000/unitMonths || amount > 8_000_000_000/unitMonths {
		return nil
	}
	date = date.UTC()
	month := int64(date.Month()-1) + amount*unitMonths
	target := time.Date(date.Year()+int(month/12), time.Month(month%12+1), 1,
		date.Hour(), date.Minute(), date.Second(), date.Nanosecond(), time.UTC)
	lastDay := target.AddDate(0, 1, -1).Day()
	result := target.AddDate(0, 0, min(date.Day(), lastDay)-1)
	if !time.UnixMilli(result.UnixMilli()).Equal(result) {
		return nil
	}
	return result
}
