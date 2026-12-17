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
	"strings"
	"unicode/utf8"
)

// Snowball's backward substring operation selects the longest matching
// suffix before testing its region. A failed guard stops that rule.
type suffixAction struct {
	region      int
	replacement string
}
type suffixTable struct {
	actions map[string]suffixAction
	longest int
}

const (
	keepSuffix   = -1
	anywhere     = 0
	afterVowel   = 1
	firstRegion  = 2
	secondRegion = 3
)

type suffixGroup struct {
	region             int
	replacement, words string
}

func newSuffixTable(groups ...suffixGroup) suffixTable {
	table := suffixTable{actions: map[string]suffixAction{}}
	for _, g := range groups {
		for _, word := range strings.Fields(g.words) {
			table.longest = max(table.longest, len(word))
			table.actions[word] = suffixAction{g.region, g.replacement}
		}
	}
	return table
}

// Offsets are byte positions in the original word. A backward replacement
// leaves the cursor before the replacement, preserving the unscanned prefix.
type suffixCursor struct {
	word    string
	end     int
	regions [4]int
}

func (c *suffixCursor) apply(table suffixTable, limit int) bool {
	var match suffixAction
	start := c.end
	for i := c.end; i > limit; {
		_, size := utf8.DecodeLastRuneInString(c.word[:i])
		i -= size
		if c.end-i > table.longest {
			break
		}
		if action, ok := table.actions[c.word[i:c.end]]; ok {
			start, match = i, action
		}
	}
	if start == c.end {
		return false
	}
	if match.region != keepSuffix {
		if start < c.regions[match.region] {
			return false
		}
		c.word = c.word[:start] + match.replacement + c.word[c.end:]
	}
	c.end = start
	return true
}

// R1 and R2 each start just after the next vowel-to-consonant transition.
func newSuffixCursor(word, vowels string) suffixCursor {
	c := suffixCursor{word: word, end: len(word), regions: [4]int{0, len(word), len(word), len(word)}}
	region := firstRegion
	prevVowel := false
	for i, r := range word {
		vowel := strings.ContainsRune(vowels, r)
		if vowel && c.regions[afterVowel] == len(word) {
			c.regions[afterVowel] = i + utf8.RuneLen(r)
		}
		if prevVowel && !vowel {
			c.regions[region] = i + utf8.RuneLen(r)
			if region == secondRegion {
				break
			}
			region++
		}
		prevVowel = vowel
	}
	return c
}

func stemArmenian(word string) string {
	c := newSuffixCursor(word, "աէիօւեոը")
	limit := c.regions[afterVowel]
	c.apply(armenianEnding, limit)
	c.apply(armenianVerb, limit)
	c.apply(armenianAdjective, limit)
	c.apply(armenianNoun, limit)
	return c.word
}

func stemBasque(word string) string {
	const vowels = "aeiou"
	c := newSuffixCursor(word, vowels)
	// RV depends on the first two letters. After two vowels, scan to
	// a consonant. After a second consonant, scan to the next vowel.
	first, n := utf8.DecodeRuneInString(word)
	second, m := utf8.DecodeRuneInString(word[n:])
	a, b := strings.ContainsRune(vowels, first), strings.ContainsRune(vowels, second)
	c.regions[afterVowel] = len(word)
	for i, r := range word[n+m:] {
		if (!a && b) || strings.ContainsRune(vowels, r) != b {
			c.regions[afterVowel] = n + m + i + utf8.RuneLen(r)
			break
		}
	}
	for c.apply(basqueVerb, 0) {
	}
	for c.apply(basqueNoun, 0) {
	}
	c.apply(basqueAdjective, 0)
	return c.word
}

// Suffix groups adapted from Snowball algorithms/armenian.sbl and basque.sbl.
// The Snowball BSD license is reproduced in NOTICE.
var armenianAdjective = newSuffixTable(
	suffixGroup{anywhere, "", `բար պես որէն ովին ակի լայն րորդ երորդ ական ալի կոտ եկեն որակ եղ վուն երեն արան են
ավետ գին իվ ատ ին`},
)
var armenianVerb = newSuffixTable(
	suffixGroup{anywhere, "", `ում վում ալու ելու վել անալ ելուց ալուց ըալ ըել ալով ելով ալիս ելիս ենալ ացնալ եցնել
ցնել նել ատել ոտել կոտել տել ված եցվել ացվել եցիր ացիր եցինք ացինք վեցիր վեցինք վեցիք
վեցին ացրիր ացրեց ացրինք ացրիք ացրին եցիք ացիք եցին ացին ացար ացավ ացանք ացաք ացան
վեցի ացրի եցար եցավ ցանք ցաք ցան ացա ացի եցա չել եցի ար ավ անք աք ան ալ ել եց աց վե ա`},
)
var armenianNoun = newSuffixTable(
	suffixGroup{anywhere, "", `ածո անակ անօց արան արք պան ստան եղէն ենք իկ իչ իք մունք յակ յուն ոնք որդ ոց չեք վածք
վոր ավոր ություն ուկ ուհի ույթ ույք ուստ ուս ցի ալիք անիք իլ իչք ունք գար ու ակ ան ք`},
)
var armenianEnding = newSuffixTable(
	suffixGroup{secondRegion, "", `ները ներն ների ներդ երից ներից երի երդ երն երը ներին ությանն ությանը ությանս ությանդ
ության երին ին սա ոջ ից երով ներով երում ներում ուն ուդ վանս վանը վանդ անը անդ վան
ոջը ոջս ոջդ ոց ուց ոջից ցից վից վի վով ով անով անում վանից ամբ ան ներ եր վա ը ն դ ց ի`},
)
var basqueVerb = newSuffixTable(
	suffixGroup{afterVowel, "", `le la tzaile aldatu atu tzailea taile tailea pera gale galea gura kura kor korra or
orra tun tuna gaitz gaitza kaitz kaitza ezin ezina tezin tezina errez erreza karri
karria tzaga tzaka tzake tzeke ez eza tzez keta eta etan pen pena tze atze kuntza
kunde kundea kune kunea kuna kera era kizun kizuna dura tura men mena go ago tio
taldi taldia aldi aldia gune gunea bide bidea pide pidea gai gaia ki kin rekin kina
kari karia ari tari etari gailu gailua kide kidea ide idea du ka kan an ean tu lari
tatu rean tarazi arazi tzat bera dako`},
	suffixGroup{secondRegion, "", `garri garria tza`},
	suffixGroup{keepSuffix, "", `atseden arabera baditu`},
)
var basqueNoun = newSuffixTable(
	suffixGroup{afterVowel, "", `ari aria bizia kari karia lari laria tari taria zain zaina tzain tzaina zale zalea
tzale tzalea aizun orde ordea burua ohi ohia kintza gintzo gintzu tzu tzua tzo tzoa
kuntza talde taldea eria keria teria di za ada tara etara tra ta tegi tegia keta z
zko zkoa ti tia tsu tsua zu zua bera pera zto ztoa asi asia gile gilea estu estua
larri larria nahi nahia koi koia oi oia goi min mina dun duna duru durua duri duria
os osa oso osoa ar ara tar dar dara tiar tiara liar liara gabe gabea kabe kabea ga ge
kada tasun tasuna asun asuna go mendu mendua mentu mentua mendi mendia zio zioa zino
zinoa zione zionea ezia degi degia egi egia toki tokia leku lekua gintza alde aldea
kalde kaldea gune gunea une unea una pe pea gibel gibela ondo ondoa arte artea aurre
aurrea etxe etxea ola ontzi ontzia gela denda taldi taldia aldi aldia te tea zaro
zaroa taro taroa oro oroa aro aroa ero eroa eroz eroza ka kan kana tako etako takoa
kote kotea tzar tzarra handi handia kondo kondoa skila no noa ño ñoa ska xka zka tila
to toa tto ttoa txo txoa txu txua anda anga urren urrena gai gaia gei geia eme emea
kume kumea sa ko eko koa ena enea ne nea kor korra ez eza eta etan ki kia kin kina tu
tua du dua ek tarik tariko tan ordu ordua oste ostea tzara ra antza behar ro giro ak
zp ket kail kaila ail kirri kirria ngo ngoa ñi sko sta koitz koitza na garren garrena
kera gerren gerrena garna kide tz tuko`},
	suffixGroup{secondRegion, "", `ora garri garria or buru ren tza`},
	suffixGroup{anywhere, "jok", `joka`},
	suffixGroup{firstRegion, "", `tzen ten en tatu`},
	suffixGroup{anywhere, "tra", `trako`},
	suffixGroup{anywhere, "minutu", `minutuko`},
	suffixGroup{keepSuffix, "", `zehar geldi igaro aurka`},
)
var basqueAdjective = newSuffixTable(
	suffixGroup{afterVowel, "", `era ero go tate tade date dade keria ki to ro la gi larik lanik ik ztik rik`},
	suffixGroup{anywhere, "z", `zlea`},
)
