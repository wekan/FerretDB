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

package metadata

import (
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type indexUsage struct {
	epoch   uint64
	since   time.Time
	indexes map[string]indexUsageCount
}

type indexUsageCount struct {
	count int64
	since time.Time
}

// registerIndexUsage starts process-local tracking when a collection is registered.
func (r *Registry) registerIndexUsage(uuid string) {
	if uuid == "" {
		return
	}
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if r.usage[uuid] == nil {
		r.usage[uuid] = &indexUsage{since: time.Now().UTC(), indexes: make(map[string]indexUsageCount)}
	}
}

// IndexUsage returns a snapshot of the collection's process-local counters.
func (r *Registry) IndexUsage(db, name, uuid string) ([]backends.IndexAccessStats, error) {
	r.rw.RLock()
	defer r.rw.RUnlock()
	collection := r.collectionGet(db, name)
	if collection == nil || uuid == "" || collection.Settings.UUID != uuid {
		return nil, nil
	}

	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	usage := r.usage[uuid]
	if usage == nil {
		return nil, nil
	}

	result := make([]backends.IndexAccessStats, 0, len(collection.Settings.Indexes))
	for _, index := range collection.Settings.Indexes {
		spec, err := index.BackendInfo()
		if err != nil {
			return nil, err
		}
		counter := usage.indexes[index.Name]
		if counter.since.IsZero() {
			counter.since = usage.since
			usage.indexes[index.Name] = counter
		}
		result = append(result, backends.IndexAccessStats{Index: spec, Ops: counter.count, Since: counter.since})
	}
	return result, nil
}

// IndexUsageTracker returns a recorder tied to the current index catalog.
// A plan from before a catalog change cannot update counters after that change.
func (r *Registry) IndexUsageTracker(uuid string) func([]string) {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	usage := r.usage[uuid]
	if usage == nil {
		return nil
	}
	epoch := usage.epoch
	return func(names []string) {
		r.usageMu.Lock()
		defer r.usageMu.Unlock()
		if r.usage[uuid] != usage || usage.epoch != epoch {
			return
		}
		for _, name := range names {
			counter := usage.indexes[name]
			if counter.since.IsZero() {
				counter.since = usage.since
			}
			counter.count++
			usage.indexes[name] = counter
		}
	}
}

func (r *Registry) indexUsageCreated(uuid string, names []string) {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if usage := r.usage[uuid]; usage != nil {
		usage.epoch++
		now := time.Now().UTC()
		for _, name := range names {
			usage.indexes[name] = indexUsageCount{since: now}
		}
	}
}

// resetIndexUsage invalidates older query plans and resets dropped indexes.
func (r *Registry) resetIndexUsage(uuid string, names []string) {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if names == nil {
		delete(r.usage, uuid)
		return
	}
	if usage := r.usage[uuid]; usage != nil {
		usage.epoch++
		for _, name := range names {
			delete(usage.indexes, name)
		}
	}
}
