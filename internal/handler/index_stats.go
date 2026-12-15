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

package handler

import (
	"context"
	"errors"
	"os"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func (h *Handler) indexStatsDocuments(ctx context.Context, collection backends.Collection) ([]*types.Document, error) {
	stats, err := backends.ReadIndexAccessStats(ctx, collection)
	if errors.Is(err, backends.ErrIndexAccessStatsUnavailable) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "$indexStats requires native index usage counters")
	}
	if err != nil {
		return nil, err
	}

	host := h.TCPHost
	if host == "" {
		host, _ = os.Hostname()
	}
	documents := make([]*types.Document, 0, len(stats))
	for _, stat := range stats {
		spec := stat.Index.Document()
		accesses := must.NotFail(types.NewDocument("ops", stat.Scans))
		if !stat.Since.IsZero() {
			accesses.Set("since", stat.Since.UTC())
		}
		documents = append(documents, must.NotFail(types.NewDocument(
			"name", stat.Index.Name, "key", must.NotFail(spec.Get("key")), "host", host, "accesses", accesses, "spec", spec,
		)))
	}
	return documents, nil
}
