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
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearchThai(t *testing.T) {
	t.Parallel()
	analyzer := languageAnalyzers["lucene.thai"]
	require.NotNil(t, analyzer)
	for input, want := range map[string][]string{

		"การที่ได้ต้องแสดงว่างานดี": {"แสดง", "งาน", "ดี"},
		"วิ่งเร็วๆ":          {"วิ่ง", "เร็ว", "เร็ว"},
		"ที่ผ่านมา":          {"ผ่าน", "มา"},
		"เปิดตัวสินค้า":      {"เปิด", "ตัว", "สินค้า"},
		"ส่งออก วันหยุด":     {"ส่ง", "ออก", "วัน", "หยุด"},
		"ผลการเรียน":         {"ผล", "เรียน"},
		"เเปลก ทํางาน ดีี":   {"แปลก", "ทำ", "งาน", "ดี"},
		"ภาษาไทย TEST ๑๒๓.๔": {"ภาษา", "ไทย", "test", "123.4"},
		"ๆ การๆ":             nil,
		"":                   nil,
	} {
		var got []string
		count := analyzer.analyze(input, func(token string) { got = append(got, token) })
		require.Equal(t, want, got, input)
		require.Equal(t, len(want), count, input)
	}
}
