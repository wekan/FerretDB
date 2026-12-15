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

package operators

import (
	stdcmp "cmp"
	"math"
	"slices"
)

const (
	percentileCompression = 100
	percentileBufferSize  = 4096
)

type percentileCentroid struct {
	mean   float64
	weight int64
}

// PercentileDigest approximates grouped percentiles with a buffered t-digest.
// It uses the arcsine scale to keep smaller centroids near the tails. Non-finite
// endpoints are counted separately so a centroid never averages infinities.
type PercentileDigest struct {
	centroids        []percentileCentroid
	count            int64
	negativeInfinity int64
	positiveInfinity int64
	min, max         float64
	dirty            bool
}

// Add records a numeric observation accepted by PercentileNumber.
func (d *PercentileDigest) Add(n float64) {
	if d.count == 0 {
		d.min, d.max = n, n
	} else {
		d.min, d.max = min(d.min, n), max(d.max, n)
	}
	d.count++
	switch {
	case math.IsInf(n, -1):
		d.negativeInfinity++
	case math.IsInf(n, 1):
		d.positiveInfinity++
	default:
		d.centroids = append(d.centroids, percentileCentroid{mean: n, weight: 1})
		d.dirty = true
		if len(d.centroids) >= percentileBufferSize {
			d.compress()
		}
	}
}

func (d *PercentileDigest) compress() {
	if !d.dirty {
		return
	}
	d.dirty = false
	slices.SortFunc(d.centroids, func(a, b percentileCentroid) int { return stdcmp.Compare(a.mean, b.mean) })
	// Preserve exact nearest ranks in small groups.
	if len(d.centroids) < percentileCompression*2 {
		return
	}

	count := float64(d.count - d.negativeInfinity - d.positiveInfinity)
	scale := func(weight int64) float64 {
		q := float64(weight) / count
		return (math.Asin(2*q-1)/math.Pi + 0.5) * percentileCompression
	}
	var below int64
	out := d.centroids[:1]
	for _, next := range d.centroids[1:] {
		last := &out[len(out)-1]
		combined := last.weight + next.weight
		if scale(below+combined)-scale(below) <= 1 {
			ratio := float64(next.weight) / float64(combined)
			mean := (1-ratio)*last.mean + ratio*next.mean
			last.mean = min(next.mean, max(last.mean, mean))
			last.weight = combined
			continue
		}
		below += last.weight
		out = append(out, next)
	}
	d.centroids = out
}

func (d *PercentileDigest) at(rank int64) float64 {
	switch {
	case rank == 0:
		return d.min
	case rank == d.count-1:
		return d.max
	case rank < d.negativeInfinity:
		return math.Inf(-1)
	case rank >= d.count-d.positiveInfinity:
		return math.Inf(1)
	}
	rank -= d.negativeInfinity
	for _, c := range d.centroids {
		if rank < c.weight {
			return c.mean
		}
		rank -= c.weight
	}
	panic("percentile rank exceeds digest weight")
}
