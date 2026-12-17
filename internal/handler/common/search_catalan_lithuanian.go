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

// Snowball's backward "do" resumes at the end of the modified word,
// including any replacement text, before attempting the next rule.
func (c *suffixCursor) applyFromEnd(table suffixTable, limit int) bool {
	c.end = len(c.word)
	return c.apply(table, limit)
}

func stemCatalan(word string) string {
	c := newSuffixCursor(word, "aeiouáàéèíïóòúü")
	c.applyFromEnd(catalanPronoun, 0)
	if !c.applyFromEnd(catalanStandard, 0) {
		c.applyFromEnd(catalanVerb, 0)
	}
	c.applyFromEnd(catalanResidual, 0)
	return catalanCleaning.Replace(c.word)
}

var catalanCleaning = strings.NewReplacer("á", "a", "à", "a", "é", "e", "è", "e", "í", "i", "ì", "i", "ó", "o", "ò", "o", "ú", "u", "ü", "u", "ï", "i", "·", ".")

func stemLithuanian(word string) string {
	// Ignore an initial a when locating R1 in words longer than six letters.
	offset := 0
	if strings.HasPrefix(word, "a") && utf8.RuneCountInString(word) > 6 {
		offset = 1
	}
	c := newSuffixCursor(word[offset:], "aeiyouąęįųėū")
	limit := offset + c.regions[firstRegion]
	c.word = word
	c.applyFromEnd(lithuanianConflicts, 0)
	c.applyFromEnd(lithuanianInflections, limit)
	c.applyFromEnd(lithuanianConsonants, 0)
	for c.applyFromEnd(lithuanianDerivations, limit) {
	}
	c.applyFromEnd(lithuanianConsonants, 0)
	c.applyFromEnd(lithuanianGD, 0)
	return strings.TrimSuffix(c.word, "'")
}

// Suffix groups adapted from Snowball algorithms/catalan.sbl and
// lithuanian.sbl. The Snowball BSD license is reproduced in NOTICE.
var catalanPronoun = newSuffixTable(
	suffixGroup{firstRegion, "", `'s 'hi 'ho 'l 'ls -ls -la -les -li vos se nos -nos -us us 'n 'ns -n -ns 'm -me -m -te
't li lo los me sela selo selas selos le la las les ens ho hi`},
)

var catalanStandard = newSuffixTable(
	suffixGroup{firstRegion, "", `ar atge formes icte ictes ell ells ella és ès esc essa et ets eta eres eries ers ina
ines able ls ió itat itats itzar iva ives ivisme ius fer ment amen ament aments ments
ot sfera al als era ana iste aire eria esa eses esos or ícia ícies icis ici íci ícis
ària àries alla ció cions nça nces ó dor all il ístic enc enca ís issa issos íssem
íssiu issem isseu ísseu ós osa dora dores dors adura ble bles ívol ívola dís egar
ejar ificar itar ables adors idores idors adora ació doras dur dures allengües ant
ants ancia ancies atòria atòries tori toris ats ions ota isam ors ora ores isament
bilitat bilitats ivitat ivitats ari aris ionisme ionista ionistes ialista ialistes
ialisme ialismes ud uts uds encia encies ència ències ïtat ïtats atiu atius atives
ativa ativitat ativitats ible ibles assa asses assos ent ents íssim íssima íssims
íssimes ìssem ìsseu ìssin ims ima imes isme ista ismes istes inia inies íinia ínies
ita ites triu trius oses osos ient otes ots`},
	suffixGroup{secondRegion, "", `acions ada ades`},
	suffixGroup{secondRegion, "log", `logía logíes logia logies logi logis lógica lógics lógiques`},
	suffixGroup{secondRegion, "ic", `ic ica ics iques`},
	suffixGroup{firstRegion, "c", `quíssim quíssims quíssimes quíssima`},
)

var catalanVerb = newSuffixTable(
	suffixGroup{firstRegion, "", `ador adora adors adores re ie ent ents udes arà eren ará arían arías arán arás aríais
aria arian arien aries aràs aría aréis aríamos aremos ara aré arés erían erías erán
erás eríais ería eréis eríamos eremos erá eré er erau erass irían irías irán irás
iríais iría iréis iríamos iremos irá iré írem íreu íeu ia ies íem ìeu ien at ut uda
ava aves avem ávem àvem àveu áveu aven au ats asseu esseu eresseu àsseu àssem àssim
àssiu essen esses assen asses assim assiu éssen ésseu éssim éssiu éssem í ares àrem
àreu àren aríem aríeu areu aren ant ïm ïu és ïen en es em am ams ïa ïes dre eix eixer
tzar eixes ides ïdes it ït ïda aba ada ades ida ía iera ad ed its id ids ase iese
aste iste an aban ían aran ieran asen iesen aron ieron ado ido iendo ió ar ir as ieu
ii io ià ess essin essis ass assin assis essim èssim èssiu abas adas idas ías aras
ieras ases ieses ís áis abais íais arais ierais aseis ieseis asteis isteis ados idos
amos ábamos íamos imos ques áramos iéramos iésemos ásemos ira iran irem iren ires
ireu iria irien iries irà iràs irè irìem irìeu isquen iguem igueu esqui esquin esquis
eixi eixin eixis eixen eixo isin isis esques sis sin int iríem iríeu isc atges esca
esquen issen isses issin issis isca issiu issim ïsc ïsca ïssin íssiu íssim ïssis
ïguem ïgueu ïra ïren ïres ïsquen ïsques ïssen ïsses ïxo ïxen ïxes ïx ixo ixen ixes ix
ixa inin inis ini ineu itza itzi itzeu itzis itzo itz itzà arem in às iï iïn iïs`},
	suffixGroup{secondRegion, "", `ando`},
)

var catalanResidual = newSuffixTable(
	suffixGroup{firstRegion, "", `os a o á à í ó e é eu iu is i ir s ì itz ï ïn ïs it`},
	suffixGroup{firstRegion, "ic", `iqu`},
)

var lithuanianInflections = newSuffixTable(
	suffixGroup{anywhere, "", `as ias is ys o io ui iui ą ią į u iu e yje y au i an ai iai ų ių ams am iams iam us
ius ais iais uose iuose uos iuos uosna iuosna ysna asis aisi osi ųsi uisi ąsi usi esi
uo a ia os ios oj oje ioje osna iosna om oms ioms omis iomis ose iose on ion ė ės ei
ę ėj ėje ėms es ėmis ėse ėsna ėn aus iaus umi iumi uje iuje iau ūs ums umis un iun
ies ens enio eniui enį imi eniu enyje ie enie enys ims enims enis imis enimis yse
enyse iem iems ame iame uosi iuosi iesi asi iasi amės iamės at ate iat iate atės
iatės isi im imės it ite ome ot ote ėjo ėjosi otės eisi ėsi ėm ėme ėmės ėt ėte ėtės
ausi omės siu siuosi si siesi s ysis sim sime sit site čiau čiausi tum tumei tumeis
tumeisi tųsi tumėm tumėme tumėmės tute tumėt tumėte tumėtės k ki kimės uoti iuoti
auti iauti oti ioti ėti yti inti inėti enti telėti terėti ti ąs iąs įs tųs simės
sitės kite`},
)

var lithuanianDerivations = newSuffixTable(
	suffixGroup{anywhere, "", `ing išk ėt ot uot iuot yt iuk iul ėl yl učiuk uliuk utėait ok iok sv šv zgan op iop
ain ykšt ykšč esn aus iaus ias oj ioj aj iaj ąj iąj uoj iuoj iej ųj iųj ies uos iuos
ais iais os ios ąs iąs dav ant iant int ėj ę ėję ęs siant dam auj jam iau am`},
)

var lithuanianConflicts = newSuffixTable(
	suffixGroup{anywhere, "aitė", `aite`},
	suffixGroup{anywhere, "aitė", `aitės`},
	suffixGroup{anywhere, "uotė", `uotės`},
	suffixGroup{anywhere, "uotė", `uote`},
	suffixGroup{anywhere, "ėjimas", `ėjime`},
	suffixGroup{anywhere, "esys", `esiu`},
	suffixGroup{anywhere, "asys", `asius`},
	suffixGroup{anywhere, "avimas", `avime`},
	suffixGroup{anywhere, "ojimas", `ojime`},
	suffixGroup{anywhere, "okatė", `okatės`},
	suffixGroup{anywhere, "okatė", `okate`},
)

var lithuanianConsonants = newSuffixTable(
	suffixGroup{anywhere, "t", `č`},
	suffixGroup{anywhere, "d", `dž`},
)

var lithuanianGD = newSuffixTable(
	suffixGroup{anywhere, "g", `gd`},
)
