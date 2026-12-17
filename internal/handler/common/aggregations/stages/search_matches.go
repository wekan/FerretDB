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
	"math"
	"os"
	"slices"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

// One slot per query term. A field generation resets its weighted count,
// while a clause generation counts the term only once across all paths.
// Reuse the same spill file for every document and both BM25 passes.
type matchCounter struct {
	clause, field uint64
	weight        float64
}

type searchMatches struct {
	presenceOnly   bool
	ctx            context.Context
	policy         fusionDiskPolicy
	stats          *aggregations.StageExecutionStats
	memory         map[int64]matchCounter
	keys           []int64
	clause, field  uint64
	matched        int
	file           *os.File
	end, low, high int64
	err            error
}

func (m *searchMatches) Close() {
	if m.file != nil {
		_ = m.file.Close()
		_ = os.Remove(m.file.Name())
	}
}

func (m *searchMatches) beginClause(presenceOnly bool) {
	m.presenceOnly = presenceOnly
	m.clause++
	m.matched = 0
	clear(m.memory)
}

func (m *searchMatches) beginField() {
	m.field++
	m.keys = m.keys[:0]
	m.low, m.high = math.MaxInt64, -1
}

const matchRecordSize = 24

func (m *searchMatches) read(slot int64) matchCounter {
	if m.file == nil {
		return m.memory[slot]
	}
	if slot >= m.end || m.err != nil {
		return matchCounter{}
	}
	var b [matchRecordSize]byte
	if _, m.err = m.file.ReadAt(b[:], slot*matchRecordSize); m.err != nil {
		return matchCounter{}
	}
	return decodeMatch(b[:])
}

func decodeMatch(b []byte) matchCounter {
	return matchCounter{
		clause: binary.LittleEndian.Uint64(b[:8]),
		field:  binary.LittleEndian.Uint64(b[8:16]),
		weight: math.Float64frombits(binary.LittleEndian.Uint64(b[16:])),
	}
}

func (m *searchMatches) write(slot int64, v matchCounter) {
	var b [matchRecordSize]byte
	binary.LittleEndian.PutUint64(b[:8], v.clause)
	binary.LittleEndian.PutUint64(b[8:16], v.field)
	binary.LittleEndian.PutUint64(b[16:], math.Float64bits(v.weight))
	_, m.err = m.file.WriteAt(b[:], slot*matchRecordSize)
	m.end = max(m.end, slot+1)
}

func (m *searchMatches) add(slot int64, weight float64) {
	if m.err != nil {
		return
	}
	if m.presenceOnly {
		m.matched = 1
		return
	}
	if m.memory == nil && m.file == nil {
		m.memory = make(map[int64]matchCounter)
	}
	if m.file != nil {
		if m.err = m.ctx.Err(); m.err != nil {
			return
		}
	}
	v := m.read(slot)
	if m.err != nil {
		return
	}
	if v.clause != m.clause {
		v.clause = m.clause
		m.matched++
	}
	if v.field != m.field {
		v.field = m.field
		v.weight = 0
		m.low = min(m.low, slot)
		m.high = max(m.high, slot)
		if m.file == nil {
			m.keys = append(m.keys, slot)
		}
	}
	v.weight += weight
	if m.file != nil {
		m.write(slot, v)
		return
	}
	m.memory[slot] = v
	// Include the map key, counter, ordered key slice and growth overhead.
	if int64(len(m.memory))*80 <= m.policy.memoryLimit {
		return
	}
	if !m.policy.allowDiskUse {
		m.err = handlererrors.NewCommandErrorMsg(handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, "Search exceeded its match counter memory limit and disk use is disabled")
		return
	}
	m.file, m.err = os.CreateTemp("", "ferretdb-search-*.matches")
	if m.err != nil {
		return
	}
	if m.stats != nil {
		m.stats.Spills++
	}
	for slot, v := range m.memory {
		if m.err = m.ctx.Err(); m.err != nil {
			return
		}
		m.write(slot, v)
		if m.err != nil {
			return
		}
	}
	m.memory = nil
	m.keys = nil
}

// Slots are assigned in lexical order so both paths sum BM25 scores
// in the same order, including after a mid-field spill.
func (m *searchMatches) each(visit func(int64, float64) error) error {
	if m.err != nil {
		return m.err
	}
	if m.file == nil {
		slices.Sort(m.keys)
		for _, slot := range m.keys {
			if err := visit(slot, m.memory[slot].weight); err != nil {
				return err
			}
		}
		return nil
	}
	// Read adjacent counters together, including gaps in sparse matches.
	const block = 128
	var buf [block * matchRecordSize]byte
	for start := m.low; start <= m.high; start += block {
		if err := m.ctx.Err(); err != nil {
			return err
		}
		n := min(int64(block), m.high-start+1)
		if _, err := m.file.ReadAt(buf[:n*matchRecordSize], start*matchRecordSize); err != nil {
			return err
		}
		for i := range n {
			v := decodeMatch(buf[i*matchRecordSize:])
			if v.field == m.field {
				if err := visit(start+i, v.weight); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
