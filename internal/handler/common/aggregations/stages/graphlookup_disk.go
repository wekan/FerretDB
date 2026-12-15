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
	"fmt"
	"hash/maphash"
	"os"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

const graphDiskBuckets = 1 << 16

// graphDiskIndex keeps graph records in a private file. Only the fixed-size
// bucket directory and the offsets of the most recent records stay in memory.
type graphDiskIndex struct {
	file    *os.File
	seed    maphash.Seed
	buckets [graphDiskBuckets]int64
	end     int64
	vertex  int64
}

func spillGraph(ctx context.Context, index *graphIndex) (_ *graphDiskIndex, resultErr error) {
	file, err := os.CreateTemp("", "ferretdb-graph-*.spill")
	if err != nil {
		return nil, err
	}
	disk := &graphDiskIndex{file: file, seed: maphash.MakeSeed()}
	defer func() {
		if resultErr != nil {
			disk.Close()
		}
	}()
	offsets := make([]int64, len(index.vertices))
	for position, vertex := range index.vertices {
		if err := disk.addVertex(ctx, position, vertex.doc); err != nil {
			return nil, err
		}
		offsets[position] = disk.vertex
	}
	for _, entry := range index.entries {
		if err := disk.writeEntry(ctx, offsets[entry.vertex], entry.key); err != nil {
			return nil, err
		}
	}
	return disk, nil
}

func (d *graphDiskIndex) Close() {
	_ = d.file.Close()
	_ = os.Remove(d.file.Name())
}

func (d *graphDiskIndex) addVertex(ctx context.Context, position int, doc *types.Document) error {
	raw, err := sjson.Marshal(doc)
	if err != nil {
		return err
	}
	offset, err := d.write(ctx, d.vertex, int64(position), raw)
	if err != nil {
		return err
	}
	d.vertex = offset
	return nil
}

func (d *graphDiskIndex) writeEntry(ctx context.Context, vertex int64, key any) error {
	doc := types.MakeDocument(1)
	doc.Set("key", key)
	raw, err := sjson.Marshal(doc)
	if err != nil {
		return err
	}
	bucket := d.bucket(key)
	offset, err := d.write(ctx, d.buckets[bucket], vertex, raw)
	if err != nil {
		return err
	}
	d.buckets[bucket] = offset
	return nil
}

func (d *graphDiskIndex) bucket(key any) uint16 {
	return uint16(maphash.String(d.seed, graphBucketKey(key)))
}

// BSON comparison resolves collisions. Equal keys must share the same bucket,
// including numbers represented by different BSON numeric types.
func graphBucketKey(key any) string {
	switch key := key.(type) {
	case string:
		return "s:" + key
	case types.ObjectID:
		return "o:" + string(key[:])
	case int32:
		return graphBucketKey(float64(key))
	case int64:
		return graphBucketKey(float64(key))
	case types.Decimal128:
		// The same rounded double for equivalent numeric keys gives a
		// common hash bucket; BSON comparison still decides equality.
		number, _ := strconv.ParseFloat(key.String(), 64)
		return graphBucketKey(number)
	case float64:
		if key == 0 {
			key = 0 // Collapse negative and positive zero.
		}
		return "n:" + strconv.FormatFloat(key, 'g', -1, 64)
	default:
		return fmt.Sprintf("%T", key)
	}
}

// Each record has a previous record pointer, a vertex offset or ordinal,
// and a payload length. Offsets are one-based so zero ends a chain.
const graphDiskHeaderSize = 24

func (d *graphDiskIndex) write(ctx context.Context, previous, value int64, raw []byte) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var header [graphDiskHeaderSize]byte
	binary.LittleEndian.PutUint64(header[:8], uint64(previous))
	binary.LittleEndian.PutUint64(header[8:16], uint64(value))
	binary.LittleEndian.PutUint64(header[16:], uint64(len(raw)))
	if _, err := d.file.Write(header[:]); err != nil {
		return 0, err
	}
	if _, err := d.file.Write(raw); err != nil {
		return 0, err
	}
	offset := d.end + 1
	d.end += int64(graphDiskHeaderSize + len(raw))
	return offset, nil
}

func (d *graphDiskIndex) read(ctx context.Context, offset int64) (previous, value int64, raw []byte, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	var header [graphDiskHeaderSize]byte
	if _, err = d.file.ReadAt(header[:], offset-1); err != nil {
		return
	}
	previous = int64(binary.LittleEndian.Uint64(header[:8]))
	value = int64(binary.LittleEndian.Uint64(header[8:16]))
	length := binary.LittleEndian.Uint64(header[16:])
	if length > uint64(d.end-offset-graphDiskHeaderSize+1) {
		err = fmt.Errorf("invalid graph spill record length %d", length)
		return
	}
	raw = make([]byte, int(length))
	_, err = d.file.ReadAt(raw, offset-1+graphDiskHeaderSize)
	return
}

func (d *graphDiskIndex) visitKey(ctx context.Context, key any, visit func(int, graphVertex) error) error {
	bucketKey := graphBucketKey(key)
	for offset := d.bucketHead(bucketKey); offset != 0; {
		previous, vertex, raw, err := d.read(ctx, offset)
		if err != nil {
			return err
		}
		offset = previous
		keyDoc, err := sjson.Unmarshal(raw)
		if err != nil {
			return err
		}
		stored, err := keyDoc.Get("key")
		if err != nil {
			return err
		}
		if graphBucketKey(stored) != bucketKey || types.CompareForAggregation(stored, key) != types.Equal {
			continue
		}
		_, position, raw, err := d.read(ctx, vertex)
		if err != nil {
			return err
		}
		if err := visitGraphDiskVertex(position, raw, visit); err != nil {
			return err
		}
	}
	return nil
}

func (d *graphDiskIndex) bucketHead(key string) int64 {
	return d.buckets[uint16(maphash.String(d.seed, key))]
}

func (d *graphDiskIndex) visitAll(ctx context.Context, visit func(int, graphVertex) error) error {
	for offset := d.vertex; offset != 0; {
		previous, position, raw, err := d.read(ctx, offset)
		if err != nil {
			return err
		}
		if err := visitGraphDiskVertex(position, raw, visit); err != nil {
			return err
		}
		offset = previous
	}
	return nil
}

func visitGraphDiskVertex(position int64, raw []byte, visit func(int, graphVertex) error) error {
	doc, err := sjson.Unmarshal(raw)
	if err != nil {
		return err
	}
	size, err := graphDocumentSize(doc)
	if err != nil {
		return err
	}
	return visit(int(position), graphVertex{doc, size})
}
