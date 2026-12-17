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
	"unicode/utf8"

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
const CollationKeyVersion = "6/" + collate.UnicodeVersion + "/" + collate.CLDRVersion + "/" + norm.Version + "/" + cases.UnicodeVersion + "/" + unicode.Version

// CollatedKeysFunction is persisted in triggers alongside the key format version.
const CollatedKeysFunction = "ferret_collated_index_keys_v1"

// CollatedSparseKeysFunction omits documents missing every indexed path.
const CollatedSparseKeysFunction = "ferret_collated_sparse_index_keys_v1"

type indexCollator struct {
	japanese                                    bool
	kanaSecondary                               *collate.Collator
	scriptOrder                                 [][]*unicode.RangeTable
	scriptPrimary                               *collate.Collator
	austrianPrimary                             *collate.Collator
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
	case "zh@collation=stroke", "zh_Hant@collation=pinyin":
	// These ICU names already match the Unicode locale extension.
	case "de_AT@collation=phonebook":
		// Start from the Austrian base. German phonebook expands ä to ae.
		hasVariant = false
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
	result.japanese = name == "ja"
	tertiary := true
	strength, _ := spec.Get("strength")
	switch strength {
	case int32(1), int64(1), float64(1):
		tertiary = false
		result.caseLevel = level == true
		result.arabicPrimary = name == "ar"
		options = append(options, collate.Loose)
	case int32(2), int64(2), float64(2):
		tertiary = false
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
	if result.japanese && tertiary {
		result.kanaSecondary = collate.New(tag, append(options, collate.IgnoreCase)...)
	}
	result.scriptOrder = localeScriptOrder(name)
	if len(result.scriptOrder) > 0 {
		result.scriptPrimary = collate.New(tag, append(options, collate.Loose)...)
	}
	if name == "de_AT@collation=phonebook" {
		result.austrianPrimary = collate.New(tag, append(options, collate.Loose)...)
	}
	result.base = collate.New(tag, options...)
	return result, nil
}

// Phonebook contractions expand the umlaut with a lowercase e even
// when the vowel is uppercase. Apply this only to the case weights.
var phonebookCases = strings.NewReplacer("A\u0308", "Ae", "a\u0308", "ae", "O\u0308", "Oe", "o\u0308", "oe", "U\u0308", "Ue", "u\u0308", "ue")

// Austrian phonebooks put umlauts after all continuations of a, o and u,
// and sharp s after continuations of ss. The marker g sorts after every
// hex digit. The ordinary key breaks ties at the requested strength.
func (c *indexCollator) austrianKey(buf *collate.Buffer, value string) string {
	var out strings.Builder
	write := func(part string) {
		buf.Reset()
		out.WriteString(hex.EncodeToString(c.austrianPrimary.KeyFromString(buf, part)))
	}
	start := 0
	for i, r := range value {
		switch r {
		case '\u0308':
			// Input is NFD, so even a further accent follows this pair.
			if i == 0 || !strings.ContainsRune("aAoOuU", rune(value[i-1])) {
				continue
			}
			write(value[start:i])
		case 'ß', 'ẞ':
			write(value[start:i])
			write("ss")
		default:
			continue
		}
		out.WriteByte('g')
		start = i + utf8.RuneLen(r)
	}
	write(value[start:])
	return out.String()
}

// localeScriptOrder lists the scripts moved ahead of the default letter
// order. Use the complete locale ID because search collations can have
// different priorities. Numbers and punctuation precede these groups.
func localeScriptOrder(name string) [][]*unicode.RangeTable {
	var first *unicode.RangeTable
	switch name {
	case "zh", "zh_Hant", "zh@collation=stroke", "zh_Hant@collation=pinyin":
		first = unicode.Han
	case "ja":
		return [][]*unicode.RangeTable{{unicode.Latin}, {unicode.Hiragana, unicode.Katakana}, {unicode.Han}}
	case "ko":
		return [][]*unicode.RangeTable{{unicode.Hangul}, {unicode.Han}}
	case "sr_Latn":
		return [][]*unicode.RangeTable{{unicode.Latin}, {unicode.Cyrillic}}
	case "be", "bg", "bs_Cyrl", "kk", "ky", "mk", "mn", "ru", "sr", "uk":
		first = unicode.Cyrillic
	case "ar", "fa", "fa_AF", "ps", "ug", "ur":
		first = unicode.Arabic
	case "el":
		first = unicode.Greek
	case "he", "yi":
		first = unicode.Hebrew
	case "ka":
		first = unicode.Georgian
	case "hy":
		first = unicode.Armenian
	case "th":
		first = unicode.Thai
	case "km":
		first = unicode.Khmer
	case "lo":
		first = unicode.Lao
	case "my":
		first = unicode.Myanmar
	case "hi", "mr", "kok", "bn", "as", "pa", "gu", "or", "ta", "te", "kn", "ml", "si":
		return indicScriptOrder(name)
	case "ne":
		first = unicode.Devanagari
	default:
		return nil
	}
	return [][]*unicode.RangeTable{{first}}
}

// Most Indic collations move the local script to the front of a
// common sequence. Malayalam and Punjabi also prioritize other scripts.
func indicScriptOrder(name string) [][]*unicode.RangeTable {
	if name == "ml" {
		return [][]*unicode.RangeTable{
			{unicode.Malayalam}, {unicode.Latin}, {unicode.Devanagari}, {unicode.Arabic},
			{unicode.Tamil}, {unicode.Kannada}, {unicode.Telugu}, {unicode.Bengali},
			{unicode.Gurmukhi}, {unicode.Gujarati}, {unicode.Oriya}, {unicode.Sinhala},
		}
	}
	first := map[string]*unicode.RangeTable{
		"bn": unicode.Bengali, "as": unicode.Bengali,
		"pa": unicode.Gurmukhi, "gu": unicode.Gujarati, "or": unicode.Oriya,
		"ta": unicode.Tamil, "te": unicode.Telugu,
		"kn": unicode.Kannada, "si": unicode.Sinhala,
	}[name]
	if first == nil {
		first = unicode.Devanagari
	}
	order := [][]*unicode.RangeTable{{first}}
	for _, script := range []*unicode.RangeTable{
		unicode.Devanagari, unicode.Bengali, unicode.Gurmukhi, unicode.Gujarati, unicode.Oriya,
		unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam, unicode.Sinhala,
	} {
		if script != first {
			order = append(order, []*unicode.RangeTable{script})
		}
	}
	if name == "pa" {
		order = append(order, []*unicode.RangeTable{unicode.Arabic})
	}
	return order
}

func (c *indexCollator) scriptRank(r rune) byte {
	// Assign enclosed letters and other compatibility symbols the script
	// of their base. Keep the original text for the actual collation weights.
	if unicode.IsSymbol(r) || unicode.Is(unicode.Nl, r) {
		if d := norm.NFKD.PropertiesString(string(r)).Decomposition(); len(d) != 0 {
			r, _ = utf8.DecodeRune(d)
		}
	}
	if !unicode.IsLetter(r) {
		return '1'
	}
	for i, group := range c.scriptOrder {
		if unicode.In(r, group...) {
			return '2' + byte(i)
		}
	}
	return '2' + byte(len(c.scriptOrder))
}

// Keep complete runs together for numeric ordering and contractions. At a
// run boundary, a lower-ranked continuation sorts before another hex digit,
// a higher-ranked one after it. Both sort after the end marker '!'.
func (c *indexCollator) scriptKey(buf *collate.Buffer, value string) string {
	var out strings.Builder
	var rank, previous byte
	start := 0
	flush := func(end int) {
		buf.Reset()
		weights := c.scriptPrimary.KeyFromString(buf, value[start:end])
		if len(weights) == 0 {
			return
		}
		// A fully shifted run (for example a hyphen) can separate
		// two runs of the same script. Keep their weights adjacent.
		if rank != previous {
			if previous != 0 {
				if rank < previous {
					out.WriteByte('"')
				} else {
					out.WriteByte('g')
				}
			}
			out.WriteByte(rank)
		}
		out.WriteString(hex.EncodeToString(weights))
		previous = rank
	}
	for i, r := range value {
		// Combining marks follow their base. Formatting characters must
		// not split a run of letters or a numeric comparison.
		if unicode.IsMark(r) || unicode.In(r, unicode.Cf) {
			continue
		}
		next := c.scriptRank(r)
		if rank != 0 && next != rank {
			flush(i)
			start = i
		}
		rank = next
	}
	flush(len(value))
	return out.String()
}

// expandKanaVowels works on NFD text. A dakuten or handakuten does not
// change the vowel. A second length mark has no preceding kana of its own.
func expandKanaVowels(value string) string {
	if !strings.ContainsRune(value, 'ー') {
		return value
	}
	var vowel rune
	return strings.Map(func(r rune) rune {
		if r == 'ー' && vowel != 0 {
			out := vowel
			vowel = 0
			return out
		}
		if r == '\u3099' || r == '\u309a' {
			return r
		}
		k := r
		if k >= 'ぁ' && k <= 'ゖ' {
			k += 'ァ' - 'ぁ'
		}
		switch {
		case strings.ContainsRune("ァアカサタナハマャヤラヮワヵｧｬｱｶｻﾀﾅﾊﾏﾔﾗﾜ", k):
			vowel = 'ア'
		case strings.ContainsRune("ィイキシチニヒミリヰｨｲｷｼﾁﾆﾋﾐﾘ", k):
			vowel = 'イ'
		case strings.ContainsRune("ゥウクスッツヌフムュユルｩｭｯｳｸｽﾂﾇﾌﾑﾕﾙ", k):
			vowel = 'ウ'
		case strings.ContainsRune("ェエケセテネヘメレヱヶｪｴｹｾﾃﾈﾍﾒﾚ", k):
			vowel = 'エ'
		case strings.ContainsRune("ォオコソトノホモョヨロヲｦｫｮｵｺｿﾄﾉﾎﾓﾖﾛ", k):
			vowel = 'オ'
		default:
			vowel = 0
		}
		return r
	}, value)
}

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
	spelling := value
	if c.japanese {
		value = expandKanaVowels(value)
	}
	buf.Reset()
	var key string
	if c.kanaSecondary != nil {
		// Compare the expanded vowels through secondary strength, then
		// distinguish the original spelling at tertiary and higher levels.
		key = hex.EncodeToString(c.kanaSecondary.KeyFromString(buf, value)) + "!"
		buf.Reset()
		key += hex.EncodeToString(c.base.KeyFromString(buf, spelling))
	} else {
		key = hex.EncodeToString(c.base.KeyFromString(buf, value))
	}
	if c.scriptPrimary != nil {
		key = c.scriptKey(buf, value) + "!" + key
	}
	if c.austrianPrimary != nil {
		key = c.austrianKey(buf, value) + "!" + key
	}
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
		for _, r := range spelling {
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
