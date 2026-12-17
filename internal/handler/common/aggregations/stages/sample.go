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
	"errors"
	"math"
	"math/rand"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// sample represents the $sample stage.
//
//	{ $sample: { size: <positive integer> } }
//
// It selects size documents pseudo-randomly from the input. If size is greater
// than or equal to the number of input documents, all of them are returned.
type sample struct {
	disk fusionDiskPolicy
	size int64
}

// newSample creates a new $sample stage.
func newSample(stage *types.Document) (aggregations.Stage, error) {
	fields, err := common.GetRequiredParam[*types.Document](stage, "$sample")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(28745),
			"the $sample stage specification must be an object")
	}

	var size int64
	for _, key := range fields.Keys() {
		if key != "size" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(28748), "unrecognized option to $sample: "+key)
		}

		size, err = parseSampleSize(must.NotFail(fields.Get(key)))
		if err != nil {
			return nil, err
		}
	}
	if !fields.Has("size") {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(28749), "$sample stage must specify a size")
	}
	if size < 0 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(28747), "size argument to $sample must not be negative")
	}

	return &sample{size: size, disk: defaultFusionDiskPolicy()}, nil
}

// parseSampleSize truncates fractions and saturates at the signed 64-bit limits.
func parseSampleSize(value any) (int64, error) {
	switch value := value.(type) {
	case int32:
		return int64(value), nil
	case int64:
		return value, nil
	case float64:
		switch {
		case math.IsNaN(value):
			return 0, nil
		case value >= float64(math.MaxInt64):
			return math.MaxInt64, nil
		case value <= float64(math.MinInt64):
			return math.MinInt64, nil
		default:
			return int64(value), nil
		}
	default:
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(28746), "size argument to $sample must be a number")
	}
}

// Process implements Stage interface.
func (s *sample) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return s.ProcessWithStats(ctx, iter, closer, nil)
}

func (s *sample) ProcessWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	// Reservoir sampling retains at most size documents without allocating a
	// buffer based on the requested size before seeing any input.
	reservoir := &fusionPayloads{policy: s.disk, stats: stats}
	closer.Add(reservoir)
	if s.size > 0 {
		for seen := int64(1); ; seen++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			_, doc, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return nil, lazyerrors.Error(err)
			}
			if seen <= s.size {
				if _, err := reservoir.add(ctx, doc); err != nil {
					return nil, err
				}
			} else if position := rand.Int63n(seen); position < s.size {
				if err := reservoir.replaceSample(ctx, int(position), doc); err != nil {
					return nil, err
				}
			}
		}
	}

	// Fisher-Yates shuffles only the offsets once the reservoir spills.
	for i := reservoir.count - 1; i > 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		j := rand.Intn(i + 1)
		if i == j {
			continue
		}
		if reservoir.file == nil {
			reservoir.records[i], reservoir.records[j] = reservoir.records[j], reservoir.records[i]
		} else if err := reservoir.swapOffsets(i, j); err != nil {
			return nil, err
		}
	}
	iter = reservoir.iterator(ctx)
	closer.Add(iter)
	return iter, nil
}

// Replacements can exceed the limit even after the sample is full.
// On disk append the new variable-length record and redirect its slot.
func (p *fusionPayloads) replaceSample(ctx context.Context, index int, doc *types.Document) error {
	if p.file == nil {
		p.retained += retainedDocumentSize(doc) - retainedDocumentSize(p.records[index])
		p.records[index] = doc
		if p.retained > p.policy.memoryLimit {
			return p.spill(ctx)
		}
		return nil
	}
	return p.write(doc, index)
}

func (p *fusionPayloads) swapOffsets(i, j int) error {
	a, b := int64(i)*8, int64(j)*8
	var left, right [8]byte
	if _, err := p.offsets.ReadAt(left[:], a); err != nil {
		return err
	}
	if _, err := p.offsets.ReadAt(right[:], b); err != nil {
		return err
	}
	if _, err := p.offsets.WriteAt(right[:], a); err != nil {
		return err
	}
	_, err := p.offsets.WriteAt(left[:], b)
	return err
}

// check interfaces
var (
	_ aggregations.Stage = (*sample)(nil)
)
