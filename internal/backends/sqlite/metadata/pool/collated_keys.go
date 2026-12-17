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

package pool

import (
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// CollationKeyVersion identifies the tables used by every persisted comparison.
// Bump the encoding revision when key generation changes independently of them.
const CollationKeyVersion = "3/" + collate.UnicodeVersion + "/" + collate.CLDRVersion + "/" + norm.Version + "/" + cases.UnicodeVersion + "/" + unicode.Version

// CollatedKeysFunction is persisted in triggers alongside the key format version.
const CollatedKeysFunction = "ferret_collated_index_keys_v1"

// CollatedSparseKeysFunction omits documents missing every indexed path.
const CollatedSparseKeysFunction = "ferret_collated_sparse_index_keys_v1"

type indexCollator struct {
	phonebook                                   bool
	arabicPrimary, arabicSecondary, kanaLevel   bool
	base                                        *collate.Collator
	caseLevel, upperFirst, spaceOnly, identical bool
	spaceWeights                                *collate.Collator
}

// IndexCollator validates the options even when the collection is empty.
func IndexCollator(raw string) (*indexCollator, error) {
	spec, err := sjson.Unmarshal([]byte(raw))
	if err != nil {
		return nil, err
	}
	locale, _ := spec.Get("locale")
	name, ok := locale.(string)
	base, variant, hasVariant := strings.Cut(name, "@collation=")
	// Translate ICU locale names only when the corresponding tailored
	// tables are available. Austrian phonebook has different primary weights.
	switch name {
	case "de@collation=phonebook":
		variant = "phonebk"
	case "fi@collation=traditional":
		variant = "standard"
	default:
		if !ok || (hasVariant && variant != "search") {
			return nil, errors.New("unsupported index locale")
		}
	}
	tag, err := language.Parse(strings.ReplaceAll(base, "_", "-"))
	if err != nil {
		return nil, err
	}
	level, _ := spec.Get("caseLevel")
	alternate, _ := spec.Get("alternate")
	first, _ := spec.Get("caseFirst")
	result := &indexCollator{phonebook: variant == "phonebk", upperFirst: first == "upper"}
	if hasVariant {
		tag, err = tag.SetTypeForKey("co", variant)
		if err != nil {
			return nil, err
		}
	}
	shifted := alternate == "shifted" || (alternate == nil && base == "th")
	variable, _ := spec.Get("maxVariable")
	result.spaceOnly = shifted && variable == "space"
	var options []collate.Option
	strength, _ := spec.Get("strength")
	switch strength {
	case int32(1), int64(1), float64(1):
		result.caseLevel = level == true
		result.arabicPrimary = name == "ar"
		options = append(options, collate.Loose)
	case int32(2), int64(2), float64(2):
		result.caseLevel = level == true
		result.arabicSecondary = name == "ar"
		options = append(options, collate.IgnoreCase)
	case nil, int32(3), int64(3), float64(3):
	case int32(5), int64(5), float64(5):
		result.identical = true
		fallthrough
	case int32(4), int64(4), float64(4):
		result.kanaLevel = name == "ja"
		tag, err = tag.SetTypeForKey("ks", "level4")
		if err != nil {
			return nil, err
		}

	default:
		return nil, errors.New("unique index collation requires strength 1 through 5")
	}
	if numeric, _ := spec.Get("numericOrdering"); numeric == true {
		options = append(options, collate.Numeric)
	}
	if shifted {
		shiftTag, err := tag.SetTypeForKey("ka", "shifted")
		if err != nil {
			return nil, err
		}
		if !result.spaceOnly {
			tag = shiftTag
		} else if tag.TypeForKey("ks") == "level4" {
			result.spaceWeights = collate.New(shiftTag, options...)
		}
	}
	result.base = collate.New(tag, options...)
	return result, nil
}

// Phonebook contractions expand the umlaut with a lowercase e even
// when the vowel is uppercase. Apply this only to the case weights.
var phonebookCases = strings.NewReplacer("A\u0308", "Ae", "a\u0308", "ae", "O\u0308", "Oe", "o\u0308", "oe", "U\u0308", "Ue", "u\u0308", "ue")

// Additional levels follow the hex key. The separator sorts before every
// hex digit so a shorter primary key still sorts first.
func (c *indexCollator) key(buf *collate.Buffer, value string) string {
	// Normalize before computing any weights. The collation tables may
	// predate canonical decompositions known to the normalization tables.
	value = norm.NFD.String(value)
	original := value
	if c.arabicPrimary {
		// Compose first so waw and yeh with hamza contribute the same
		// primary weight as isolated hamza, without changing plain waw or yeh.
		value = norm.NFD.String(strings.Map(func(r rune) rune {
			switch r {
			case 'ء', 'أ', 'إ', 'ؤ', 'ئ':
				return 'ا'
			}
			return r
		}, norm.NFC.String(value)))
	}
	if c.arabicSecondary {
		// Short vowels, shadda and sukun distinguish Arabic at tertiary
		// strength. Keep hamza above/below and the alef-madda contraction.
		value = strings.Map(func(r rune) rune {
			if r >= 0x064B && r <= 0x0652 || r == 0x0670 {
				return -1
			}
			return r
		}, value)
	}
	if c.spaceOnly {
		value = strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				// An ignorable separator preserves numeric run boundaries:
				// "1 2" has two numeric weights, while "12" has one.
				return '\u200b'
			}
			return r
		}, value)
	}
	buf.Reset()
	key := hex.EncodeToString(c.base.KeyFromString(buf, value))
	if c.caseLevel {
		// Tertiary weights would also reintroduce width and accent differences.
		// Compare the case of cased letters after compatibility decomposition.
		lower, upper := byte('1'), byte('2')
		if c.upperFirst {
			lower, upper = upper, lower
		}
		fold := cases.Fold()
		var weights strings.Builder
		letters := norm.NFKD.String(value)
		if c.phonebook {
			letters = phonebookCases.Replace(letters)
		}
		for _, r := range letters {
			weight := lower
			if unicode.IsUpper(r) || unicode.IsTitle(r) {
				weight = upper
			} else if !unicode.IsLower(r) {
				continue
			}
			// An expansion such as ß contributes a case weight for each letter.
			if r < unicode.MaxASCII {
				weights.WriteByte(weight)
				continue
			}
			// Unicode folding leaves these ligatures intact. Only expand
			// when the locale equates them with the two-letter spelling.
			if (r == 'Æ' || r == 'æ') && c.base.CompareString("æ", "ae") == 0 || (r == 'Œ' || r == 'œ') && c.base.CompareString("œ", "oe") == 0 {
				weights.WriteByte(weight)
			}
			for _, letter := range fold.String(string(r)) {
				if unicode.IsLetter(letter) {
					weights.WriteByte(weight)
				}
			}
		}
		key += "!" + weights.String()
	}
	if c.spaceWeights != nil {
		buf.Reset()
		key += "!" + hex.EncodeToString(c.spaceWeights.KeyFromString(buf, original))
	}
	if c.kanaLevel {
		// Japanese compares hiragana before katakana at the fourth level.
		// Halfwidth and fullwidth katakana share the same script weight.
		var scripts strings.Builder
		for _, r := range value {
			switch {
			case unicode.In(r, unicode.Hiragana):
				scripts.WriteByte('1')
			case unicode.In(r, unicode.Katakana):
				scripts.WriteByte('2')
			}
		}
		key += "!" + scripts.String()
	}
	if c.identical {
		// KeyFromString ends at quaternary. Canonical equivalents must still
		// compare equal when the final tie-breaker uses Unicode code points.
		key += "!" + hex.EncodeToString([]byte(original))
	}
	return key
}

func collatedKeys(sparse bool) func(...driver.Value) (driver.Value, error) {
	return func(args ...driver.Value) (driver.Value, error) {
		if len(args) < 3 {
			return nil, errors.New("missing collated index paths")
		}
		raw, ok := args[0].(string)
		if !ok {
			return nil, errors.New("missing index collation")
		}
		c, err := IndexCollator(raw)
		if err != nil {
			return nil, err
		}
		doc, paths, err := decodeIndexPaths(args[1:])
		if err != nil {
			return nil, err
		}
		collationTransform(c)(doc)
		keys, err := indexbounds.UniqueKeys(doc, paths, sparse)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(keys)
		return string(encoded), err
	}
}

// collationTransform replaces strings in private BSON values with order-preserving
// comparison keys. Document field names and all other BSON types stay unchanged.
func collationTransform(c *indexCollator) func(any) any {
	var buf collate.Buffer
	var transform func(any) any
	transform = func(value any) any {
		switch v := value.(type) {
		case string:
			return c.key(&buf, v)
		case *types.Document:
			for _, k := range v.Keys() {
				v.Set(k, transform(must.NotFail(v.Get(k))))
			}
		case *types.Array:
			for i := 0; i < v.Len(); i++ {
				must.NoError(v.Set(i, transform(must.NotFail(v.Get(i)))))
			}
		}
		return value
	}
	return transform
}
