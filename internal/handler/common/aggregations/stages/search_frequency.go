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
	"context"
	"encoding/binary"
	"os"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

// Each field has a range of slots, one per distinct query term. Empty
// slots cost no map entries and read as zero in the sparse spill file.
type searchFrequencies struct {
	memory map[int64]int64
	file   *os.File
	end    int64
	err    error
}

func (f *searchFrequencies) Close() {
	if f.file != nil {
		_ = f.file.Close()
		_ = os.Remove(f.file.Name())
	}
}

func (f *searchFrequencies) write(slot, n int64) error {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(n))
	_, err := f.file.WriteAt(buf[:], slot*8)
	f.end = max(f.end, slot+1)
	return err
}

// Predicates return a score and match flag. Preserve the first read
// error for the stage to report before accepting that document.
func (f *searchFrequencies) get(slot int64) int64 {
	if f.file == nil {
		return f.memory[slot]
	}
	if slot >= f.end || f.err != nil {
		return 0
	}
	var buf [8]byte
	_, f.err = f.file.ReadAt(buf[:], slot*8)
	return int64(binary.LittleEndian.Uint64(buf[:]))
}

func (f *searchFrequencies) increment(ctx context.Context, slot int64, policy fusionDiskPolicy, stats *aggregations.StageExecutionStats) error {
	if f.file != nil {
		n := f.get(slot)
		if f.err != nil {
			return f.err
		}
		return f.write(slot, n+1)
	}
	f.memory[slot]++
	// Include map storage and growth overhead for each 16-byte pair.
	if int64(len(f.memory))*40 <= policy.memoryLimit {
		return nil
	}
	if !policy.allowDiskUse {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, "Search exceeded its frequency memory limit and disk use is disabled")
	}
	file, err := os.CreateTemp("", "ferretdb-search-*.frequencies")
	if err != nil {
		return err
	}
	f.file = file
	if stats != nil {
		stats.Spills++
	}
	for slot, count := range f.memory {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.write(slot, count); err != nil {
			return err
		}
	}
	f.memory = nil
	return nil
}

type searchQueryTerm struct {
	word string
	slot int64
}

func (s *textClause) termSlot(term string) int64 {
	if s.synonym != "" {
		// Synonym groups and phrase sequences already use numeric IDs.
		id, _ := strconv.Atoi(term)
		return int64(id)
	}
	return s.terms[term].slot
}
