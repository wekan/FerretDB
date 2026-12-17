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

package common

import (
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/golang/geo/s2"
)

// MongoDB's S2 coverer starts at the neighbors of the cap center and
// refines large cells first. The order of equally ranked cells matters
// because a limited covering budget can stop refinement partway through.
type sphereCandidate struct {
	id       s2.CellID
	rank     int
	children []s2.CellID
}

type sphereQueue []sphereCandidate

func (q sphereQueue) place(i int, c sphereCandidate) {
	for i > 0 {
		parent := (i - 1) / 2
		if q[parent].rank <= c.rank {
			break
		}
		q[i] = q[parent]
		i = parent
	}
	q[i] = c
}

// Move the preferred child up to the vacancy, choosing the left child
// on ties, then insert the last item into the resulting path.
func (q *sphereQueue) take() sphereCandidate {
	items := *q
	first, last := items[0], items[len(items)-1]
	items = items[:len(items)-1]
	*q = items
	if len(items) > 0 {
		i := 0
		for 2*i+1 < len(items) {
			next := 2*i + 1
			if next+1 < len(items) && items[next+1].rank < items[next].rank {
				next++
			}
			items[i] = items[next]
			i = next
		}
		items.place(i, last)
	}
	return first
}

func indexCovering(region s2.Region, limits s2.RegionCoverer) (s2.CellUnion, error) {
	var result s2.CellUnion
	var queue sphereQueue
	terminal := func(id s2.CellID) bool {
		return id.Level() >= limits.MinLevel && (id.Level() >= limits.MaxLevel || region.ContainsCell(s2.CellFromCellID(id)))
	}
	add := func(id s2.CellID) {
		if terminal(id) {
			result = append(result, id)
			return
		}
		c := sphereCandidate{id: id}
		final := 0
		for _, child := range id.Children() {
			if region.IntersectsCell(s2.CellFromCellID(child)) {
				c.children = append(c.children, child)
				if terminal(child) {
					final++
				}
			}
		}
		if len(c.children) == 0 {
			return
		}
		if final == 4 && id.Level() >= limits.MinLevel {
			result = append(result, id)
			return
		}
		c.rank = id.Level()*16 + len(c.children)*4 + final
		queue = append(queue, sphereCandidate{})
		queue.place(len(queue)-1, c)
	}
	cap := region.CapBound()
	level := min(29, limits.MaxLevel, s2.MinWidthMetric.MaxLevel(2*cap.Radius().Radians()))
	if level > 0 {
		center := s2.CellIDFromLatLng(s2.LatLngFromPoint(cap.Center()))
		for _, id := range center.VertexNeighbors(level) {
			if region.IntersectsCell(s2.CellFromCellID(id)) {
				add(id)
			}
		}
	} else {
		for face := 0; face < 6; face++ {
			id := s2.CellIDFromFace(face)
			if region.IntersectsCell(s2.CellFromCellID(id)) {
				add(id)
			}
		}
	}
	// A forced minimum can override MaxCells even for a whole face.
	for len(queue) > 0 {
		if len(queue)+len(result) > 100000 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotExtractGeoKeys, "spherical index covering exceeds 100000 cells")
		}
		c := queue.take()
		if c.id.Level() >= limits.MinLevel && len(c.children) > 1 && len(result)+len(queue)+len(c.children) > limits.MaxCells {
			result = append(result, c.id)
			continue
		}
		for _, id := range c.children {
			add(id)
		}
	}
	result.Normalize()
	result.Denormalize(limits.MinLevel, 1)
	return result, nil
}
