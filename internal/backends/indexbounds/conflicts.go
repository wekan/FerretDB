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
	"context"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type conflictOwner struct {
	key string
	raw []byte
}

// ConflictSorter orders potential duplicate owners by encoded BSON key,
// retaining insertion order among equal keys. Its zero value is ready to use.
type ConflictSorter struct {
	owners []conflictOwner
	bytes  int
	spill  *boundsSortSpill
}

// Close releases temporary storage even after an interrupted scan.
func (s *ConflictSorter) Close() {
	if s.spill != nil {
		s.spill.close()
	}
	*s = ConflictSorter{}
}

// Add buffers only the encoded key and identifier, never the source document.
func (s *ConflictSorter) Add(ctx context.Context, key string, id any) error {
	raw, err := sjson.Marshal(must.NotFail(types.NewDocument("_id", id)))
	if err != nil {
		return err
	}
	// Use the duplicate report budget as the sort buffer threshold.
	return s.add(ctx, conflictOwner{key, raw}, types.MaxDocumentLen/2)
}

func (s *ConflictSorter) add(ctx context.Context, o conflictOwner, limit int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.spill == nil {
		// Allow for slice entries and backing array growth.
		s.bytes += len(o.key) + len(o.raw) + 96
		if s.bytes <= limit {
			s.owners = append(s.owners, o)
			return nil
		}
		spill, err := newBoundsSortSpill(ctx, &Bounds{})
		if err != nil {
			return err
		}
		s.spill = spill
		for _, prior := range s.owners {
			if _, err = spill.insert.ExecContext(ctx, prior.key, prior.raw, 0); err != nil {
				return err
			}
		}
		s.owners = nil
	}
	_, err := s.spill.insert.ExecContext(ctx, o.key, o.raw, 0)
	return err
}

// VisitDuplicates calls visit only for groups with at least two owners.
// The first owner is held until the next key confirms a real duplicate.
// Return false to stop at the response limit.
func (s *ConflictSorter) VisitDuplicates(ctx context.Context, visit func(first bool, id *types.Document) bool) error {
	var prev conflictOwner
	emit := func(first bool, raw []byte) (bool, error) {
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return false, err
		}
		return visit(first, doc), nil
	}
	next := func(o conflictOwner) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if prev.key == "" || CompareEncodedKeys(prev.key, o.key) != 0 {
			prev = o
			return true, nil
		}
		if prev.raw != nil {
			if ok, err := emit(true, prev.raw); !ok {
				return false, err
			}
			prev.raw = nil
		}
		return emit(false, o.raw)
	}
	if s.spill == nil {
		slices.SortStableFunc(s.owners, func(a, b conflictOwner) int { return CompareEncodedKeys(a.key, b.key) })
		for _, o := range s.owners {
			if ok, err := next(o); !ok {
				return err
			}
		}
		return ctx.Err()
	}
	spill := s.spill
	if err := spill.tx.Commit(); err != nil {
		return err
	}
	spill.tx = nil
	rows, err := spill.db.QueryContext(ctx, "SELECT key,doc FROM rows ORDER BY key COLLATE "+KeyCollation+",rowid")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var o conflictOwner
		if err := rows.Scan(&o.key, &o.raw); err != nil {
			return err
		}
		if ok, err := next(o); !ok {
			return err
		}
	}
	return rows.Err()
}

// Report groups conflicting owners up to the BSON response budget.
func (s *ConflictSorter) Report(ctx context.Context, old *backends.PreviousIndexOptions) error {
	old.Violations = types.MakeArray(0)
	var size int64
	var ids *types.Array
	return s.VisitDuplicates(ctx, func(first bool, doc *types.Document) bool {
		size += bson.DocumentSize(doc) - 5
		old.ViolationsTruncated = size > types.MaxDocumentLen/2
		if old.ViolationsTruncated && old.Violations.Len() > 0 {
			return false
		}
		if first {
			ids = types.MakeArray(2)
			old.Violations.Append(must.NotFail(types.NewDocument("ids", ids)))
		}
		ids.Append(must.NotFail(doc.Get("_id")))
		return !old.ViolationsTruncated
	})
}
