/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */
// Adapted from Apache Lucene by translating the Greek analysis rules to Go.
package common

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func greekSearchFilter() func(string) string {
	stops := loadStopWords("greek")
	return func(word string) string {
		word = strings.Map(func(r rune) rune {
			r = unicode.ToLower(r)
			switch r {
			case 'ς':
				return 'σ'
			case 'ά':
				return 'α'
			case 'έ':
				return 'ε'
			case 'ή':
				return 'η'
			case 'ί', 'ϊ', 'ΐ':
				return 'ι'
			case 'ό':
				return 'ο'
			case 'ύ', 'ϋ', 'ΰ':
				return 'υ'
			case 'ώ':
				return 'ω'
			}
			return r
		}, word)
		if stops[word] {
			return ""
		}
		s := []rune(word)
		return string(s[:greekStem(s, len(s))])
	}
}

func greekSuffix(s []rune, endings ...string) bool {
	for _, ending := range endings {
		i := len(s)
		for i > 0 && ending != "" {
			r, size := utf8.DecodeLastRuneInString(ending)
			i--
			if s[i] != r {
				break
			}
			ending = ending[:len(ending)-size]
		}
		if ending == "" {
			return true
		}
	}
	return false
}

func greekVowel(s []rune, includeY bool) bool {
	if len(s) == 0 {
		return false
	}
	r := s[len(s)-1]
	return strings.ContainsRune("αεηιοω", r) || includeY && r == 'υ'
}

func greekExceptions(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

// greekStem applies the ordered Ntais rules from Lucene's GreekStemmer.
// Rules may rewrite suffixes in place and return the new prefix length.
func greekStem(s []rune, n int) int {
	if n < 4 {
		return n
	}

	origLen := n

	n = greekRule0(s, n)
	n = greekRule1(s, n)
	n = greekRule2(s, n)
	n = greekRule3(s, n)
	n = greekRule4(s, n)
	n = greekRule5(s, n)
	n = greekRule6(s, n)
	n = greekRule7(s, n)
	n = greekRule8(s, n)
	n = greekRule9(s, n)
	n = greekRule10(s, n)
	n = greekRule11(s, n)
	n = greekRule12(s, n)
	n = greekRule13(s, n)
	n = greekRule14(s, n)
	n = greekRule15(s, n)
	n = greekRule16(s, n)
	n = greekRule17(s, n)
	n = greekRule18(s, n)
	n = greekRule19(s, n)
	n = greekRule20(s, n)

	if n == origLen {
		n = greekRule21(s, n)
	}

	return greekRule22(s, n)
}

// Rule numbers follow Lucene so the exception lists can be checked
// against the corresponding steps in the original implementation.
func greekRule0(s []rune, n int) int {
	if n > 9 && greekSuffix(s[:n], "καθεστωτοσ", "καθεστωτων") {
		return n - 4
	}

	if n > 8 && greekSuffix(s[:n], "γεγονοτοσ", "γεγονοτων") {
		return n - 4
	}

	if n > 8 && greekSuffix(s[:n], "καθεστωτα") {
		return n - 3
	}

	if n > 7 && greekSuffix(s[:n], "τατογιου", "τατογιων") {
		return n - 4
	}

	if n > 7 && greekSuffix(s[:n], "γεγονοτα") {
		return n - 3
	}

	if n > 7 && greekSuffix(s[:n], "καθεστωσ") {
		return n - 2
	}

	if n > 6 && greekSuffix(s[:n], "σκαγιου") || greekSuffix(s[:n],
		"σκαγιων", "ολογιου", "ολογιων", "κρεατοσ", "κρεατων", "περατοσ", "περατων",
		"τερατοσ", "τερατων",
	) {
		return n - 4
	}

	if n > 6 && greekSuffix(s[:n], "τατογια") {
		return n - 3
	}

	if n > 6 && greekSuffix(s[:n], "γεγονοσ") {
		return n - 2
	}

	if n > 5 && greekSuffix(s[:n], "φαγιου", "φαγιων", "σογιου", "σογιων") {
		return n - 4
	}

	if n > 5 && greekSuffix(s[:n], "σκαγια", "ολογια", "κρεατα", "περατα", "τερατα") {
		return n - 3
	}

	if n > 4 && greekSuffix(s[:n], "φαγια", "σογια", "φωτοσ", "φωτων") {
		return n - 3
	}

	if n > 4 && greekSuffix(s[:n], "κρεασ", "περασ", "τερασ") {
		return n - 2
	}

	if n > 3 && greekSuffix(s[:n], "φωτα") {
		return n - 2
	}

	if n > 2 && greekSuffix(s[:n], "φωσ") {
		return n - 1
	}

	return n
}

func greekRule1(s []rune, n int) int {
	if n > 4 && greekSuffix(s[:n], "αδεσ", "αδων") {
		n -= 4
		if !greekSuffix(s[:n],
			"οκ", "μαμ", "μαν", "μπαμπ", "πατερ", "γιαγι", "νταντ", "κυρ", "θει", "πεθερ",
		) {
			n += 2
		}
	}
	return n
}

func greekRule2(s []rune, n int) int {
	if n > 4 && greekSuffix(s[:n], "εδεσ", "εδων") {
		n -= 4
		if greekSuffix(s[:n], "οπ", "ιπ", "εμπ", "υπ", "γηπ", "δαπ", "κρασπ", "μιλ") {
			n += 2
		}
	}
	return n
}

func greekRule3(s []rune, n int) int {
	if n > 5 && greekSuffix(s[:n], "ουδεσ", "ουδων") {
		n -= 5
		if greekSuffix(s[:n],
			"αρκ", "καλιακ", "πεταλ", "λιχ", "πλεξ", "σκ", "σ", "φλ", "φρ", "βελ", "λουλ",
			"χν", "σπ", "τραγ", "φε",
		) {
			n += 3
		}
	}
	return n
}

var greekExc4 = greekExceptions("θ δ ελ γαλ ν π ιδ παρ")

func greekRule4(s []rune, n int) int {
	if n > 3 && greekSuffix(s[:n], "εωσ", "εων") {
		n -= 3
		if greekExc4[string(s[:n])] {
			n++
		}
	}
	return n
}

func greekRule5(s []rune, n int) int {
	if n > 2 && greekSuffix(s[:n], "ια") {
		n -= 2
		if greekVowel(s[:n], true) {
			n++
		}
	} else if n > 3 && greekSuffix(s[:n], "ιου", "ιων") {
		n -= 3
		if greekVowel(s[:n], true) {
			n++
		}
	}
	return n
}

var greekExc6 = greekExceptions(`
αλ αδ ενδ αμαν αμμοχαλ ηθ ανηθ αντιδ φυσ βρωμ γερ εξωδ καλπ καλλιν καταδ μουλ
μπαν μπαγιατ μπολ μποσ νιτ ξικ συνομηλ πετσ πιτσ πικαντ πλιατσ ποστελν πρωτοδ
σερτ συναδ τσαμ υποδ φιλον φυλοδ χασ`)

func greekRule6(s []rune, n int) int {
	removed := false
	if n > 3 && greekSuffix(s[:n], "ικα", "ικο") {
		n -= 3
		removed = true
	} else if n > 4 && greekSuffix(s[:n], "ικου", "ικων") {
		n -= 4
		removed = true
	}

	if removed {
		if greekVowel(s[:n], true) || greekExc6[string(s[:n])] {
			n += 2
		}
	}
	return n
}

var greekExc7 = greekExceptions("αναπ αποθ αποκ αποστ βουβ ξεθ ουλ πεθ πικρ ποτ σιχ χ")

func greekRule7(s []rune, n int) int {
	if n == 5 && greekSuffix(s[:n], "αγαμε") {
		return n - 1
	}

	if n > 7 && greekSuffix(s[:n], "ηθηκαμε") {
		n -= 7
	} else if n > 6 && greekSuffix(s[:n], "ουσαμε") {
		n -= 6
	} else if n > 5 && greekSuffix(s[:n], "αγαμε", "ησαμε", "ηκαμε") {
		n -= 5
	}

	if n > 3 && greekSuffix(s[:n], "αμε") {
		n -= 3
		if greekExc7[string(s[:n])] {
			n += 2
		}
	}

	return n
}

var greekExc8a = greekExceptions("τρ τσ")

var greekExc8b = greekExceptions(`
βετερ βουλκ βραχμ γ δραδουμ θ καλπουζ καστελ κορμορ λαοπλ μωαμεθ μ μουσουλμ ν
ουλ π πελεκ πλ πολισ πορτολ σαρακατσ σουλτ τσαρλατ ορφ τσιγγ τσοπ φωτοστεφ χ
ψυχοπλ αγ ορφ γαλ γερ δεκ διπλ αμερικαν ουρ πιθ πουριτ σ ζωντ ικ καστ κοπ λιχ
λουθηρ μαιντ μελ σιγ σπ στεγ τραγ τσαγ φ ερ αδαπ αθιγγ αμηχ ανικ ανοργ απηγ απιθ
ατσιγγ βασ βασκ βαθυγαλ βιομηχ βραχυκ διατ διαφ ενοργ θυσ καπνοβιομηχ καταγαλ
κλιβ κοιλαρφ λιβ μεγλοβιομηχ μικροβιομηχ νταβ ξηροκλιβ ολιγοδαμ ολογαλ πενταρφ
περηφ περιτρ πλατ πολυδαπ πολυμηχ στεφ ταβ τετ υπερηφ υποκοπ χαμηλοδαπ ψηλοταβ`)

func greekRule8(s []rune, n int) int {
	removed := false

	if n > 8 && greekSuffix(s[:n], "ιουντανε") {
		n -= 8
		removed = true
	} else if n > 7 && greekSuffix(s[:n], "ιοντανε") || greekSuffix(s[:n], "ουντανε", "ηθηκανε") {
		n -= 7
		removed = true
	} else if n > 6 && greekSuffix(s[:n], "ιοτανε") || greekSuffix(s[:n], "οντανε", "ουσανε") {
		n -= 6
		removed = true
	} else if n > 5 && greekSuffix(s[:n], "αγανε") || greekSuffix(s[:n], "ησανε", "οτανε", "ηκανε") {
		n -= 5
		removed = true
	}

	if removed && greekExc8a[string(s[:n])] {

		n += 4
		s[n-4] = 'α'
		s[n-3] = 'γ'
		s[n-2] = 'α'
		s[n-1] = 'ν'
	}

	if n > 3 && greekSuffix(s[:n], "ανε") {
		n -= 3
		if greekVowel(s[:n], false) || greekExc8b[string(s[:n])] {
			n += 2
		}
	}

	return n
}

var greekExc9 = greekExceptions(`
αβαρ βεν εναρ αβρ αδ αθ αν απλ βαρον ντρ σκ κοπ μπορ νιφ παγ παρακαλ σερπ σκελ
συρφ τοκ υ δ εμ θαρρ θ`)

func greekRule9(s []rune, n int) int {
	if n > 5 && greekSuffix(s[:n], "ησετε") {
		n -= 5
	}

	if n > 3 && greekSuffix(s[:n], "ετε") {
		n -= 3
		if greekExc9[string(s[:n])] || greekVowel(s[:n], false) || greekSuffix(s[:n],
			"οδ", "αιρ", "φορ", "ταθ", "διαθ", "σχ", "ενδ", "ευρ", "τιθ", "υπερθ", "ραθ",
			"ενθ", "ροθ", "σθ", "πυρ", "αιν", "συνδ", "συν", "συνθ", "χωρ", "πον", "βρ",
			"καθ", "ευθ", "εκθ", "νετ", "ρον", "αρκ", "βαρ", "βολ", "ωφελ",
		) {
			n += 2
		}
	}

	return n
}

func greekRule10(s []rune, n int) int {
	if n > 5 && greekSuffix(s[:n], "οντασ", "ωντασ") {
		n -= 5
		if n == 3 && greekSuffix(s[:n], "αρχ") {
			n += 3
			s[n-3] = 'ο'
		}
		if greekSuffix(s[:n], "κρε") {
			n += 3
			s[n-3] = 'ω'
		}
	}

	return n
}

func greekRule11(s []rune, n int) int {
	if n > 6 && greekSuffix(s[:n], "ομαστε") {
		n -= 6
		if n == 2 && greekSuffix(s[:n], "ον") {
			n += 5
		}
	} else if n > 7 && greekSuffix(s[:n], "ιομαστε") {
		n -= 7
		if n == 2 && greekSuffix(s[:n], "ον") {
			n += 5
			s[n-5] = 'ο'
			s[n-4] = 'μ'
			s[n-3] = 'α'
			s[n-2] = 'σ'
			s[n-1] = 'τ'
		}
	}
	return n
}

var greekExc12a = greekExceptions("π απ συμπ ασυμπ ακαταπ αμεταμφ")

var greekExc12b = greekExceptions("αλ αρ εκτελ ζ μ ξ παρακαλ αρ προ νισ")

func greekRule12(s []rune, n int) int {
	if n > 5 && greekSuffix(s[:n], "ιεστε") {
		n -= 5
		if greekExc12a[string(s[:n])] {
			n += 4
		}
	}

	if n > 4 && greekSuffix(s[:n], "εστε") {
		n -= 4
		if greekExc12b[string(s[:n])] {
			n += 3
		}
	}

	return n
}

var greekExc13 = greekExceptions("διαθ θ παρακαταθ προσθ συνθ")

func greekRule13(s []rune, n int) int {
	if n > 6 && greekSuffix(s[:n], "ηθηκεσ") {
		n -= 6
	} else if n > 5 && greekSuffix(s[:n], "ηθηκα", "ηθηκε") {
		n -= 5
	}

	removed := false

	if n > 4 && greekSuffix(s[:n], "ηκεσ") {
		n -= 4
		removed = true
	} else if n > 3 && greekSuffix(s[:n], "ηκα", "ηκε") {
		n -= 3
		removed = true
	}

	if removed && (greekExc13[string(s[:n])] || greekSuffix(s[:n], "σκωλ", "σκουλ", "ναρθ", "σφ", "οθ", "πιθ")) {
		n += 2
	}

	return n
}

var greekExc14 = greekExceptions(`
φαρμακ χαδ αγκ αναρρ βρομ εκλιπ λαμπιδ λεχ μ πατ ρ λ μεδ μεσαζ υποτειν αμ αιθ
ανηκ δεσποζ ενδιαφερ δε δευτερευ καθαρευ πλε τσα`)

func greekRule14(s []rune, n int) int {
	removed := false

	if n > 5 && greekSuffix(s[:n], "ουσεσ") {
		n -= 5
		removed = true
	} else if n > 4 && greekSuffix(s[:n], "ουσα", "ουσε") {
		n -= 4
		removed = true
	}

	if removed && (greekExc14[string(s[:n])] || greekVowel(s[:n], true) || greekSuffix(s[:n],
		"ποδαρ", "βλεπ", "πανταχ", "φρυδ", "μαντιλ", "μαλλ", "κυματ", "λαχ", "ληγ",
		"φαγ", "ομ", "πρωτ",
	)) {
		n += 3
	}

	return n
}

var greekExc15a = greekExceptions(`
αβαστ πολυφ αδηφ παμφ ρ ασπ αφ αμαλ αμαλλι ανυστ απερ ασπαρ αχαρ δερβεν δροσοπ
ξεφ νεοπ νομοτ ολοπ ομοτ προστ προσωποπ συμπ συντ τ υποτ χαρ αειπ αιμοστ ανυπ
αποτ αρτιπ διατ εν επιτ κροκαλοπ σιδηροπ λ ναυ ουλαμ ουρ π τρ μ`)

var greekExc15b = greekExceptions("ψοφ ναυλοχ")

func greekRule15(s []rune, n int) int {
	removed := false
	if n > 4 && greekSuffix(s[:n], "αγεσ") {
		n -= 4
		removed = true
	} else if n > 3 && greekSuffix(s[:n], "αγα", "αγε") {
		n -= 3
		removed = true
	}

	if removed {
		cond1 :=
			greekExc15a[string(s[:n])] || greekSuffix(s[:n], "οφ", "πελ", "χορτ", "λλ", "σφ", "ρπ", "φρ", "πρ", "λοχ", "σμην")

		cond2 := greekExc15b[string(s[:n])] || greekSuffix(s[:n], "κολλ")

		if cond1 && !cond2 {
			n += 2
		}
	}

	return n
}

var greekExc16 = greekExceptions("ν χερσον δωδεκαν ερημον μεγαλον επταν")

func greekRule16(s []rune, n int) int {
	removed := false
	if n > 4 && greekSuffix(s[:n], "ησου") {
		n -= 4
		removed = true
	} else if n > 3 && greekSuffix(s[:n], "ησε", "ησα") {
		n -= 3
		removed = true
	}

	if removed && greekExc16[string(s[:n])] {
		n += 2
	}

	return n
}

var greekExc17 = greekExceptions("ασβ σβ αχρ χρ απλ αειμν δυσχρ ευχρ κοινοχρ παλιμψ")

func greekRule17(s []rune, n int) int {
	if n > 4 && greekSuffix(s[:n], "ηστε") {
		n -= 4
		if greekExc17[string(s[:n])] {
			n += 3
		}
	}

	return n
}

var greekExc18 = greekExceptions("ν ρ σπι στραβομουτσ κακομουτσ εξων")

func greekRule18(s []rune, n int) int {
	removed := false

	if n > 6 && greekSuffix(s[:n], "ησουνε", "ηθουνε") {
		n -= 6
		removed = true
	} else if n > 4 && greekSuffix(s[:n], "ουνε") {
		n -= 4
		removed = true
	}

	if removed && greekExc18[string(s[:n])] {
		n += 3
		s[n-3] = 'ο'
		s[n-2] = 'υ'
		s[n-1] = 'ν'
	}
	return n
}

var greekExc19 = greekExceptions("παρασουσ φ χ ωριοπλ αζ αλλοσουσ ασουσ")

func greekRule19(s []rune, n int) int {
	removed := false

	if n > 6 && greekSuffix(s[:n], "ησουμε", "ηθουμε") {
		n -= 6
		removed = true
	} else if n > 4 && greekSuffix(s[:n], "ουμε") {
		n -= 4
		removed = true
	}

	if removed && greekExc19[string(s[:n])] {
		n += 3
		s[n-3] = 'ο'
		s[n-2] = 'υ'
		s[n-1] = 'μ'
	}
	return n
}

func greekRule20(s []rune, n int) int {
	if n > 5 && greekSuffix(s[:n], "ματων", "ματοσ") {
		n -= 3
	} else if n > 4 && greekSuffix(s[:n], "ματα") {
		n -= 2
	}
	return n
}

// Rule 21 removes common inflections only if the earlier rules
// left the length unchanged.
func greekRule21(s []rune, n int) int {
	if n > 9 && greekSuffix(s[:n], "ιοντουσαν") {
		return n - 9
	}

	if n > 8 && greekSuffix(s[:n], "ιομασταν", "ιοσασταν", "ιουμαστε", "οντουσαν") {
		return n - 8
	}

	if n > 7 && greekSuffix(s[:n],
		"ιεμαστε", "ιεσαστε", "ιομουνα", "ιοσαστε", "ιοσουνα", "ιουνται", "ιουνταν",
		"ηθηκατε", "ομασταν", "οσασταν", "ουμαστε",
	) {
		return n - 7
	}

	if n > 6 && greekSuffix(s[:n],
		"ιομουν", "ιονταν", "ιοσουν", "ηθειτε", "ηθηκαν", "ομουνα", "οσαστε",
		"οσουνα", "ουνται", "ουνταν", "ουσατε",
	) {
		return n - 6
	}

	if n > 5 && greekSuffix(s[:n],
		"αγατε", "ιεμαι", "ιεται", "ιεσαι", "ιοταν", "ιουμα", "ηθεισ", "ηθουν",
		"ηκατε", "ησατε", "ησουν", "ομουν", "ονται", "ονταν", "οσουν", "ουμαι",
		"ουσαν",
	) {
		return n - 5
	}

	if n > 4 && greekSuffix(s[:n],
		"αγαν", "αμαι", "ασαι", "αται", "ειτε", "εσαι", "εται", "ηδεσ", "ηδων",
		"ηθει", "ηκαν", "ησαν", "ησει", "ησεσ", "ομαι", "οταν",
	) {
		return n - 4
	}

	if n > 3 && greekSuffix(s[:n], "αει", "εισ", "ηθω", "ησω", "ουν", "ουσ") {
		return n - 3
	}

	if n > 2 && greekSuffix(s[:n], "αν", "ασ", "αω", "ει", "εσ", "ησ", "οι", "οσ", "ου", "υσ", "ων") {
		return n - 2
	}

	if n > 1 && greekVowel(s[:n], true) {
		return n - 1
	}

	return n
}

func greekRule22(s []rune, n int) int {
	if greekSuffix(s[:n], "εστερ", "εστατ") {
		return n - 5
	}

	if greekSuffix(s[:n], "οτερ", "οτατ", "υτερ", "υτατ", "ωτερ", "ωτατ") {
		return n - 4
	}

	return n
}
