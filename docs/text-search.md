# Local text search

Start the pipeline with `$search` for ranked documents or `$searchMeta` for
counts alone. FerretDB scans the collection in its local aggregation engine.
Omitting `index` selects `"default"`. If no default definition exists,
FerretDB uses its built-in standard analyzer. Proxy connections
depend on the upstream server's own search capabilities.

## Wildcard field paths

Use a [wildcard path](https://www.mongodb.com/docs/search/query/path-construction/)
to select string fields by name in a `text` or `phrase` query. For example,
the following query searches `title` and every indexed string under
`translations`, including nested documents and documents in arrays.

```javascript
db.articles.aggregate([{ $search: {
  index: "words",
  phrase: {
    path: ["title", { wildcard: "translations.*" }],
    query: "green pear"
  }
} }])
```

A star matches zero or more characters, including dots, in a case-sensitive
field path. Use `{ wildcard: "*" }` for all indexed string fields. Consecutive
stars are invalid. The same field and analyzer are counted once even when
several patterns select them. A wildcard selects each field's primary
mapping. To include a named analyzer, add a separate
`{ value: "title", multi: "words" }` entry to the path array.

FerretDB discovers matching fields in the current input before scoring
or counting. It keeps field names in memory and reuses the same document
buffer for discovery, fuzzy expansion and scoring. This buffer can spill
to disk when `allowDiskUse` is enabled. Explicit paths avoid discovery.

## Phrase search

Use `phrase` in `$search`, `$searchMeta` or a `compound` clause. Each phrase
must match inside one string. Words in separate fields or separate elements
of an array cannot form a phrase. An array of query strings supplies
alternatives. A string mapping accepts `indexOptions: "positions"` or
`"offsets"`. Omitting the option also enables phrase matching.

```javascript
const phrase = {
  path: ["title", "body"],
  query: ["red apple", "green pear"],
  slop: 1
};
db.articles.aggregate([
  { $search: { phrase } },
  { $project: { title: 1, score: { $meta: "searchScore" } } }
]);
db.articles.aggregate([{ $searchMeta: { phrase, count: { type: "total" } } }]);
```

With the standard analyzer, `red apple` matches exactly at the default
`slop: 0`. A slop of 1 also permits `red fresh apple`. Swapping the two
words to `apple red` requires 2. A repeated word needs a distinct occurrence.
The matcher compares the spread of the differences between document and
query positions. For each matching first word it weights the closest
match by 1 divided by one plus that spread before BM25 scoring.

The English analyzer preserves a gap for removed stopwords. The Ukrainian
analyzer treats alternative dictionary forms as one position. Ordinary
Ukrainian `text` queries with `matchCriteria: "all"` also accept any lemma
of each word. Named synonyms also support `slop` as described
[below](#match-synonyms). `fuzzy` and `matchCriteria` are
unavailable on local `phrase` queries.

## Collation and search scores

A local `$search` or `$searchMeta` stage uses the search analyzer for
tokenization and keeps exact `equals` filters independent of the aggregate
collation. Later stages use the command's collation. For example, the
tenant filter below selects only `A`. The label comparison matches both
`École` and `ECOLE`, and ties on search score sort `Item2` before `Item10`.

```javascript
db.articles.aggregate([
  { $search: { compound: {
    must: [{ text: { path: "body", query: "apple" } }],
    filter: [{ equals: { path: "tenant", value: "A" } }]
  } } },
  { $match: { label: "ecole" } },
  { $sort: { score: { $meta: "searchScore" }, key: 1 } },
  { $project: { label: 1, score: { $meta: "searchScore" } } }
], { collation: { locale: "en", strength: 1, numericOrdering: true } })
```

For `$text` queries, the text matcher handles language and case options.
Other predicates and ordinary sort fields use the operation locale.
Use `{ $meta: "textScore" }` with `$text` in find or aggregate. A document
without the requested score raises error 40218 in a metadata expression.

## Search operators

```javascript
const text = {
  path: ["title", "comments.body"],
  query: "release notes",
  matchCriteria: "all"
};

db.articles.aggregate([
  { $search: { text, count: { type: "total" } } },
  { $limit: 5 },
  { $project: {
    title: 1,
    relevance: { $meta: "searchScore" },
    matches: "$$SEARCH_META.count.total"
  } }
]);

db.articles.aggregate([{ $searchMeta: { text, count: { type: "total" } } }]);
```

The first query returns up to five hits containing both terms, which can
occur in different fields. The second returns one count document even when
there are no matches. The default count key is `lowerBound`. The scan computes
an exact count even above an optional positive lower-bound threshold.

## Named text indexes

Create the collection first. The local search catalog stores definitions by
collection UUID and shares names with [vector indexes](vector-search.md).
A text definition controls tokenization during scans. It does not create an
inverted index or accelerate reads. Use a backend with collection UUIDs and
search catalog support.

```javascript
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "codes", type: "search",
    definition: { mappings: { dynamic: true }, analyzer: "lucene.keyword" }
  }]
});
db.articles.aggregate([{ $listSearchIndexes: { name: "codes" } }]);
db.articles.aggregate([
  { $search: { index: "codes", text: { path: "code", query: "AB-42" } } }
]);
db.runCommand({
  updateSearchIndex: "articles", name: "codes",
  definition: {
    mappings: { dynamic: true },
    analyzer: "lucene.whitespace", searchAnalyzer: "lucene.keyword"
  }
});
db.runCommand({ dropSearchIndex: "articles", name: "codes" });
```

The same `index` option works in `$searchMeta`. Unknown names fail.
An update replaces the definition and keeps its type. Omitting `type`
during creation selects `search`. Use dynamic or static mappings.
The field analyzer defaults to `lucene.standard`. The query analyzer
defaults to the field analyzer. The local approximations are as follows.

| Analyzer | Tokenization |
| --- | --- |
| `lucene.standard` | Lowercase runs of Unicode letters, numbers and marks |
| `lucene.simple` | Lowercase runs of letters |
| `lucene.whitespace` | Split on whitespace, preserving case and punctuation |
| `lucene.keyword` | Keep each nonempty string as one case-sensitive token |

### Language analyzers

Choose a [language analyzer](https://www.mongodb.com/docs/search/indexes/analyzers/language/)
for the index or for individual string fields. The following example matches
a Finnish title containing `talossa` when the query is `talo`.

```javascript
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "translations",
    definition: {
      mappings: {
        fields: {
          titleFi: { type: "string", analyzer: "lucene.finnish" },
          titleEn: { type: "string", analyzer: "lucene.english" }
        }
      }
    }
  }]
});
db.articles.aggregate([{ $search: {
  index: "translations", text: { path: "titleFi", query: "talo" }
} }]);
```

Append one of the following names to `lucene.` in lowercase.

- `arabic`, `armenian`, `basque`, `bengali`, `brazilian`, `bulgarian`, `catalan`, `cjk`, `czech`
- `danish`, `dutch`, `english`, `finnish`, `french`, `galician`
- `german`, `greek`, `hindi`, `hungarian`, `indonesian`, `irish`, `italian`
- `latvian`, `lithuanian`, `norwegian`, `persian`, `portuguese`
- `romanian`, `russian`, `sorani`, `spanish`, `swedish`, `thai`, `turkish`, `ukrainian`

These analyzers lowercase words and remove stopwords. Most use the
standard tokenizer and Snowball stemming. Turkish uses
language-specific casing. The named `lucene.romanian` analyzer uses the
[Romanian stopword list from Apache Lucene](https://github.com/apache/lucene/blob/main/lucene/analysis/common/src/resources/org/apache/lucene/analysis/ro/stopwords.txt)
and treats cedilla and comma-below spellings alike when stemming. For
example, a query for `și casa` matches `caselor` even with `matchCriteria`
set to `all`. A standalone Romanian `snowballStemming` filter only stems
tokens. The list does not apply to ordinary `$text` indexes.

The `lucene.arabic` analyzer converts decimal digits to ASCII and checks
stopwords before normalizing letters and removing vowel marks and tatweel.
It uses light Arabic stemming. A query for `كتاب 123` matches
`وَالْكِتَابَات ١٢٣` with `matchCriteria` set to `all`.

The `lucene.armenian` and `lucene.basque` analyzers lowercase tokens,
remove their language's stopwords, and apply Snowball suffix rules.
With `matchCriteria` set to `all`, the Armenian query `այս աշխատանքի`
matches `աշխատանքները` and the Basque query `baina liburuetan` matches
`liburuak`. For stemming alone use `snowballStemming` with `stemmerName`
set to `armenian` or `basque`. Add a `lowercase` filter before it for
mixed-case input.

The `lucene.bengali` and `lucene.hindi` analyzers convert decimal digits
to ASCII and compose Indic character sequences before normalizing spelling,
removing stopwords and applying light stemming. For example, `বারী 123`
matches `বাড়ী ১২৩` in Bengali, and `हिंदी 123` matches `हिन्दी १२३` in
Hindi with `matchCriteria` set to `all`.

The `lucene.brazilian` analyzer removes Portuguese stopwords before
folding common accents and applying Brazilian Portuguese stemming.
For example, `brasil boate` matches `Brasília e boates` with
`matchCriteria` set to `all`. Tokens shorter than three characters or
longer than 29 keep their accents. The `lucene.portuguese` analyzer
continues to use Snowball.

The `lucene.bulgarian` analyzer removes common definite articles and
plural endings, so `град` matches `градовете`. It also handles vowel
changes such as `компютър` and `компютри`. The `lucene.czech` analyzer
handles case and possessive endings and consonant changes. A query for
`český kluk` matches `Čeští kluci` with `matchCriteria` set to `all`.
Both analyzers lowercase words and remove stopwords before stemming.

The `lucene.catalan` analyzer removes elided articles and pronouns such
as `l’` and `d'` before checking stopwords. It keeps the middle dot in
`col·legi` inside the word during tokenization. A query for `escoles`
matches `L’ESCOLA`.

The `lucene.lithuanian` analyzer removes stopwords and handles changes
to consonants across inflections. For example, `medžių` matches `medžiai`
and `knyga` matches `knygose`. For stemming alone use `catalan` or
`lithuanian` as the `stemmerName` in a `snowballStemming` filter.

The `lucene.cjk` analyzer groups adjacent Han, Hiragana, Katakana and
Hangul characters into overlapping pairs, including across script changes.
For example, `東京都` produces `東京` and `京都`. Either pair matches, while
a query for `京` alone only matches an isolated `京`. Whitespace and
punctuation end a run. Full-width Latin letters and digits and half-width
katakana are normalized, so `ｶﾞｲﾄﾞ` matches `ガイド`. Mixed English words
are lowercased and common English stopwords are removed. Use this analyzer
for character pairs without dictionary-based word segmentation.

The `lucene.galician` analyzer removes stopwords and applies ordered
suffix rules with exceptions for particular words and endings. For
example, `corresponderá` matches `correspondente`.

The `lucene.greek` analyzer folds final sigma to sigma and normalizes
modern Greek vowels with tonos or dialytika before removing stopwords.
It applies the Ntais stemming rules from Apache Lucene. For example,
`άνθρωπος` and `των ανθρώπων` both match `Οι ΑΝΘΡΩΠΟΙ`.

The `lucene.indonesian` analyzer removes particles and possessive
pronouns, then uses the remaining syllable count to decide whether to
remove prefixes and suffixes. A query for `melaksanakan buku` matches
`pelaksanaan dan bukunya` with `matchCriteria` set to `all`.

The `lucene.latvian` analyzer strips inflectional endings and restores
consonants changed by certain endings. For example, `vilnis` matches
`viļņu` and `tirgus` matches `tirgiem`. Both analyzers lowercase tokens
and remove stopwords before stemming.

The `lucene.irish` analyzer recognizes straight and curly apostrophes in
elisions such as `d’athair`, discards standalone mutation prefixes and
handles initial mutations such as `nÉireann` before Snowball stemming.
A query for `athair` matches `d’athair`.

The `lucene.persian` analyzer splits words at zero-width non-joiners,
converts decimal digits to ASCII and normalizes Arabic and Persian letter
variants before stopword filtering and suffix removal. For example,
`خورد كتاب 123` matches `می‌خورد و کتابها ۱۲۳` with `matchCriteria` set
to `all`.

The `lucene.sorani` analyzer normalizes Kurdish letter variants and
decimal digits, removes stopwords, and strips postpositions, possessives
and noun endings. It keeps zero-width non-joiners inside tokens during
analysis. For example, `پیاو دەرگا 123` matches `ئەم پیاوە و دەرگاکان ١٢٣`
with `matchCriteria` set to `all`.

The `lucene.thai` analyzer uses a bundled ICU dictionary to split Thai
text without spaces. It normalizes Thai vowels and decimal digits,
repeats the preceding word for `ๆ`, lowercases Latin text and removes
Thai stopwords. For example, `สินค้า 123` matches `เปิดตัวสินค้า ๑๒๓`
with `matchCriteria` set to `all`. Ambiguous compounds and unfamiliar
names may split differently from Lucene's Java word iterator.

The `lucene.ukrainian` analyzer uses the embedded Morfologik Ukrainian
search dictionary 4.9.1. It normalizes apostrophes, stress marks, soft
hyphens and the letters ґ and г, lowercases input and removes stopwords.
For each known word it emits the dictionary forms, including proper names
with their original capitalization. Unknown tokens retain their normalized
spelling. The dictionary adds about 7 MiB to the binary and needs no JVM.

Set a string field's `analyzer` to `lucene.ukrainian` in the search index
mapping. With that mapping on `body`, this query matches
`ЧИТАЛИ книги та користувалися комп’ютерами`.

```javascript
db.articles.aggregate([{ $search: {
  index: "words",
  text: { path: "body", query: "читати книга комп'ютер", matchCriteria: "all" }
} }])
```

Ambiguous words can produce several lemmas. Local phrase positions and
scores for these words can differ from Atlas. This analyzer applies to
search index mappings and does not change the languages accepted by `$text`.

Token boundaries, stopwords and stems can differ from Lucene. A query
consisting entirely of stopwords produces no hits.

For control over the order of these steps, use a custom analyzer with
`tokenFilters: [{ type: "lowercase" }, { type: "snowballStemming", stemmerName: "finnish" }]`.
The [stemming filter](https://www.mongodb.com/docs/search/indexes/analyzers/token-filters/)
accepts the names above without the `lucene.` prefix, plus `porter`.
The `bengali`, `brazilian`, `bulgarian`, `cjk`, `czech`, `galician`, `greek`, `hindi`,
`indonesian`, `latvian`, `persian`, `sorani`, `thai` and `ukrainian` analyzers are unavailable as Snowball filters.
The custom Arabic filter uses Snowball stemming. Use `{ type: "porterStemming" }` for the original English
Porter algorithm. Both filters preserve stopwords unless another filter
removes them.

### Custom analyzers

Define [custom analyzers](https://www.mongodb.com/docs/search/indexes/analyzers/custom/)
inside the index. Their names are local to that definition. Use them as
`analyzer` or `searchAnalyzer` at index level, on string fields or in
named `multi` mappings. For example, this definition converts underscores
to spaces, splits words, lowercases them, then removes the word `the`.

```javascript
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "labels",
    definition: {
      mappings: { dynamic: true },
      analyzer: "labelWords",
      analyzers: [{
        name: "labelWords",
        charFilters: [{ type: "mapping", mappings: { "_": " " } }],
        tokenizer: { type: "whitespace" },
        tokenFilters: [
          { type: "lowercase" },
          { type: "stopword", tokens: ["the"], ignoreCase: false }
        ]
      }]
    }
  }]
});
db.articles.aggregate([{ $search: {
  index: "labels", text: { path: "label", query: "release" }
} }]);
```

The query matches `THE_RELEASE`. Character filters and token filters each
run in array order. Names must be unique and cannot start with `lucene.`,
`builtin.` or `mongodb.`.

- `mapping` replaces the longest matching input first. The local engine
  rejects chains whose worst-case byte expansion exceeds 16 times the input.
- `keyword` keeps the whole value. `standard` splits on characters outside
  Unicode letters, marks and numbers. `whitespace` splits on spaces and other
  whitespace. The latter two split long tokens at `maxTokenLength` (default
  255 Unicode code points). Custom tokenizers preserve case.
- `regexSplit` takes a delimiter `pattern` in Go regular expression syntax.
  Java-specific features such as lookbehind are unavailable.
- `lowercase` converts tokens to lowercase. `length` keeps tokens between
  inclusive `min` and `max` bounds (defaults 0 and 255 code points).
  `stopword` removes listed `tokens` and defaults to `ignoreCase: true`.

### Search prefixes in HTML content

The following analyzer strips markup, splits visible text into words and
indexes lowercase prefixes of each word during the scan. Use a separate
query analyzer so a long query does not also match on its shortest prefix.

```javascript
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "bodyPrefixes",
    definition: {
      mappings: { dynamic: true },
      analyzer: "prefixes",
      searchAnalyzer: "words",
      analyzers: [
        {
          name: "prefixes",
          charFilters: [{ type: "htmlStrip", ignoredTags: [] }],
          tokenizer: { type: "standard" },
          tokenFilters: [
            { type: "lowercase" }, { type: "asciiFolding" },
            { type: "edgeGram", minGram: 2, maxGram: 12, termNotInBounds: "include" }
          ]
        },
        {
          name: "words",
          tokenizer: { type: "standard" },
          tokenFilters: [{ type: "lowercase" }, { type: "asciiFolding" }]
        }
      ]
    }
  }]
});
db.articles.aggregate([{ $search: {
  index: "bodyPrefixes", text: { path: "body", query: "caf" }
} }]);
```

This matches `<b>Caf&eacute;</b>`. The local implementation supports these
[character filters](https://www.mongodb.com/docs/search/indexes/analyzers/character-filters/),
[tokenizers](https://www.mongodb.com/docs/search/indexes/analyzers/tokenizers/)
and [token filters](https://www.mongodb.com/docs/search/indexes/analyzers/token-filters/).

- `htmlStrip` joins text across inline tags such as `sea<strong>shell</strong>`
  and inserts newlines at other tags, so `north<hr>south` yields separate
  words with the standard tokenizer. It skips comments, decodes entities
  and preserves literal CDATA. List names in `ignoredTags` to retain their
  original markup. Script and style bodies are skipped even when their
  tags are retained. The filter recognizes Lucene's 259 named references
  and decimal and hexadecimal numeric references. For example, `&nbsp;`
  becomes a space and `&#x6D;oon` becomes `moon`. A semicolon is optional
  only at the end of the field, so `&copycat` stays literal. Quoted attributes may
  contain angle brackets. An unfinished tag such as `<a href=unfinished`
  leaves `unfinished` searchable. Unclosed comments and script or style
  bodies are discarded. The test suite checks all 54 examples from
  Lucene's `testMalformedHTML`. Other malformed inputs may differ.
  Stored values remain unchanged.
- `asciiFolding` uses the [Lucene folding table](https://github.com/apache/lucene/blob/main/lucene/analysis/common/src/java/org/apache/lucene/analysis/miscellaneous/ASCIIFoldingFilter.java).
  For example, `Café` becomes `Cafe`, `ﬃ` becomes `ffi` and `⑳` becomes
  `20`. Characters outside the table stay unchanged, including separate
  combining accents. Set `originalTokens: "include"` to emit the original
  token too when folding changes it.
- `nGram` emits substrings and `edgeGram` emits prefixes. As tokenizers they
  process the entire field value, including spaces. As filters they process
  each incoming token. Set `termNotInBounds: "include"` on a filter to keep
  the original when its length falls outside the range. The default is
  `"omit"`. Local scans allow one gram component per analyzer, with
  `1 <= minGram <= maxGram <= 255` measured in Unicode code points.

### Static and mixed mappings

Declare searchable paths under `fields`. With `dynamic: false`, omitted
fields cannot match a search clause. A `document` mapping controls its own
children, including objects inside arrays. Each level defaults to static
mapping. Set `dynamic: true` at a level to include unspecified fields there.
Explicit mappings take precedence.

```javascript
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "articlesByTenant",
    definition: {
      mappings: {
        dynamic: false,
        fields: {
          tenantId: { type: "token" },
          title: { type: "string" },
          code: { type: "string", analyzer: "lucene.keyword" },
          comments: { type: "document", fields: { body: { type: "string" } } },
          popularity: { type: "number" }
        }
      }
    }
  }]
});
db.articles.aggregate([{ $search: {
  index: "articlesByTenant",
  compound: {
    filter: [{ equals: { path: "tenantId", value: "acme" } }],
    must: [{ text: { path: ["title", "comments.body"], query: "release" } }]
  }
} }]);
```

Use `string` for text and `token` for exact string equality. Other equality
types are `number`, `boolean`, `date` and `objectId`. Numeric score expressions
use their fallback for unmapped paths. A field accepts one mapping per supported type.
A string field can override `analyzer` and `searchAnalyzer`. An explicit
field analyzer also sets the query analyzer unless the field specifies both.
For multi-path queries, FerretDB groups fields by analyzer pair and applies
`matchCriteria` within each group. Matching groups contribute to the score.

Mappings control search matching. Returned documents still contain unmapped
fields unless you project them out.

### Search one field in several ways

Use an array of [field types](https://www.mongodb.com/docs/search/indexes/field-types/token-type/)
when both text and equality queries target the same field. Use `multi` on
the string mapping to select an alternate analyzer by name.

```javascript
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "titles",
    definition: {
      mappings: {
        dynamic: false,
        fields: {
          title: [
            { type: "token" },
            { type: "string", multi: {
              whole: { type: "string", analyzer: "lucene.keyword" }
            } }
          ]
        }
      }
    }
  }]
});

const whole = { value: "title", multi: "whole" };
db.articles.aggregate([{ $search: {
  index: "titles", text: { path: ["title", whole], query: "Release Notes" }
} }]);
db.articles.aggregate([{ $searchMeta: {
  index: "titles", equals: { path: "title", value: "Release Notes" }
} }]);
```

The first query combines ordinary word matches with a case-sensitive
whole-title match. Use `path: whole` alone to require the whole title.
The second query counts exact matches through the token mapping.
An unknown [alternate path](https://www.mongodb.com/docs/search/query/path-construction/)
contributes no matches. Duplicate field types and nested `multi` definitions
are rejected when the index is created or updated.

## Tenant-scoped queries

A later `$match` cannot change search counts. Put the tenant restriction
inside `compound.filter` so it applies before counting, ranking and limiting.
Supply the tenant ID from authenticated server state and use the same
restriction in every fusion branch.

```javascript
function searchArticles(tenantId, query) {
  if (typeof tenantId !== "string" || !tenantId) throw new Error("Missing tenant");
  const compound = {
    filter: [{ equals: { path: "tenantId", value: tenantId } }],
    must: [{ text: { path: "title", query } }]
  };
  return db.articles.aggregate([
    { $search: { compound, count: { type: "total" } } },
    { $limit: 5 },
    { $project: { title: 1, total: "$$SEARCH_META.count.total" } }
  ]);
}
```

Use the same compound query in `$searchMeta` for counts alone.
Each clause accepts a nonempty array of `text`, `phrase`, `equals` or nested `compound`
queries. All `filter` and `must` conditions must match. Any `mustNot` match
excludes a document. Set `minimumShouldMatch` to require a number of `should`
matches. With only `should`, at least one match is required. With a `must`
or `filter` clause, `should` matches are optional by default.

Only matching `must` and `should` scores are added. An `equals` match scores
one and checks a single dotted path for a string, number, boolean, date,
ObjectId or explicit null. Strings are case sensitive. Any matching array
element qualifies, so store a single tenant ID per document for exclusive
ownership. Missing fields never match.

## Adjust relevance

Use one [score modifier](https://www.mongodb.com/docs/search/query/score/modify-score/)
inside a `text`, `phrase`, `equals` or `compound` operator. For example, give each title
match two points, add one point for a featured article, then multiply the
sum by the article's editorial weight.

```javascript
db.articles.aggregate([
  { $search: { compound: {
    must: [{ text: {
      path: "title", query: "release", score: { constant: { value: 2 } }
    } }],
    should: [{ equals: { path: "featured", value: true } }],
    score: { boost: { path: "stats.weight", undefined: 1 } }
  } } },
  { $project: { title: 1, relevance: { $meta: "searchScore" } } }
]);
```

A featured match with weight 3 scores 9. Missing or nonnumeric fields use
`undefined`, which defaults to zero. A zero score still counts as a match.
For a fixed positive multiplier use `score: { boost: { value: 3 } }`.
A modifier inside `filter` or `mustNot` cannot contribute to the parent
score.

### Compute a score

Use `score.function` to combine the current operator's relevance with numeric
fields. This query adds one point for nine views and two points for 99 views.

```javascript
db.articles.aggregate([
  { $search: { text: {
    path: "title", query: "release",
    score: { function: { add: [
      { score: "relevance" },
      { log1p: { path: { value: "stats.views", undefined: 0 } } }
    ] } }
  } } },
  { $project: { title: 1, relevance: { $meta: "searchScore" } } }
]);
```

- `add` and `multiply` take arrays of at least two expressions. Use
  `{ constant: -2 }` to subtract two points in an addition.
- `{ path: "stats.views" }` uses zero for a missing or nonnumeric value.
  The object form above lets you change the fallback.
- `log` computes the base-10 logarithm. `log1p` adds one before taking it.
- `{ gauss: { path: "ageDays", origin: 0, offset: 2, scale: 5, decay: 0.5 } }`
  gives a two-day-old article 1, a seven-day-old article 0.5 and a
  twelve-day-old article 0.0625. Distance beyond the offset is divided by
  the positive scale and squared to form the exponent of the decay factor.
  Offset defaults to zero and decay defaults to 0.5.

Negative intermediate values participate in arithmetic. A negative or
nonfinite final function score becomes zero and the document still matches.

## Text matching and ranking

Both `path` and `query` accept a string or an array of strings. Dotted paths
traverse arrays. The default analyzer lowercases runs of Unicode letters, numbers
and marks. The default `matchCriteria` is `"any"`. Select a language analyzer for
stemming. With synonyms, omitted `matchCriteria` uses phrase matching.

Local text search uses [BM25](https://www.mongodb.com/docs/search/query/score/get-details/)
with `k1 = 1.2` and `b = 0.75`. Each field contributes separately. For a
field with tokens in N documents, a term present in n of them contributes

```text
idf = ln(1 + (N - n + 0.5) / (n + 0.5))
score = idf * frequency / (frequency + 1.2 * (0.25 + 0.75 * length / averageLength))
```

Length counts tokens across all values of the field in one document.
Repeating a term increases its score with diminishing returns. FerretDB
sums the contributions across terms and fields, then applies score modifiers.
Higher scores come first and ties retain input order. Local tokenization,
field lengths and fuzzy weighting can produce different scores from Atlas.

Ranked text queries buffer the input to compute statistics before applying
compound filters. Other tenants' documents can influence relevance even
when results and counts are filtered. Input documents can spill to disk
with `allowDiskUse: true`. The offset table spills with the documents. The score
sort spills separately when its estimated size exceeds 100 MiB. Equal
scores retain input order across sorted batches. BM25 document frequencies
also spill separately at an estimated 100 MiB. FerretDB stores counters
by field and query term in a temporary file.

Per-document match counters have their own estimated 100 MiB limit.
With `allowDiskUse: true`, the stage reuses one temporary file across
documents. Repeated matches contribute to each field's score, but the
same term counts only once toward `matchCriteria: "all"` across fields.
With `allowDiskUse: false`, exceeding the limit returns a memory-limit
error. Query terms, field totals and phrase positions stay in memory.

Exact `$searchMeta` queries with explicit paths skip input buffering and ranking. An
all-term count can still spill match counters. An any-term count only
needs to track whether a term matched.

### Match synonyms

Store [synonym rules](https://www.mongodb.com/docs/search/indexes/synonyms/)
in an ordinary collection in the same database. Reference it by name in
the index and choose the mapping in the text query.

```javascript
db.articleTerms.insertMany([
  { mappingType: "equivalent", synonyms: ["car", "vehicle", "motor car"] },
  { mappingType: "explicit", input: ["nyc"], synonyms: ["new york"] }
]);
db.runCommand({
  createSearchIndexes: "articles",
  indexes: [{
    name: "withTerms",
    definition: {
      mappings: { dynamic: true },
      synonyms: [{
        name: "aliases",
        analyzer: "lucene.standard",
        source: { collection: "articleTerms" }
      }]
    }
  }]
});
db.articles.aggregate([{ $search: {
  index: "withTerms",
  text: { path: "title", query: "red vehicle", synonyms: "aliases", matchCriteria: "all" }
} }]);
```

The example matches `red car`. Equivalent rules work in both directions.
Explicit rules replace their inputs. Here `nyc` finds `new york`. Add
`nyc` to the output list to match the abbreviation as well.

To allow gaps in a synonym phrase, use `phrase` with `slop`.

```javascript
db.articles.aggregate([{ $search: {
  index: "withTerms",
  phrase: { path: "title", query: "nyc vehicle", synonyms: "aliases", slop: 1 }
} }]);
```

With the rules above, this matches `new busy york car` and
`new york small vehicle`. The expanded phrase shares a single allowance.
Matching `new busy york small vehicle` requires a slop of 2. Words from
different replacements of the same input cannot be combined, and one
word occurrence cannot satisfy two positions. A positive slop gives each
starting occurrence the weight of its closest match. The default of zero
still requires contiguous words.

For nonzero slop, FerretDB tracks partial position assignments in memory.
Each active set has an estimated 25 MiB limit. Exceeding it returns a
search error even when the synonym dictionary can spill to disk. A
smaller slop reduces the number of assignments for repeated words.

- For `text`, choose `any` or `all` to combine query terms. Each synonym group counts
  as one condition. Without `matchCriteria`, each query string must match
  in order as a contiguous phrase within one field value. An array of
  query strings offers alternative phrases.
- FerretDB expands the longest matching input once and counts alternatives
  together for local BM25. Phrases use analyzed tokens. Overlapping rules
  and positions around removed stopwords can differ from Atlas.
- With `lucene.ukrainian`, each word in the query, rule and field can
  have several dictionary forms. One shared form at each position is
  enough. For example, an explicit rule with `input: ["столиця"]` and
  `synonyms: ["Київ"]` lets the phrase `столиця книга` match `Києва книги`
  with zero slop. Multiple forms of one word cannot satisfy two positions
  or increase the frequency of the same match.
- Use the same analyzer for the mapping, field and query. Gram analyzers
  and the `fuzzy` option cannot be combined with synonym expansion.
- Each search stage scans the selected source once at execution time.
  Edits take effect on the next query. FerretDB validates every rule,
  including rules that do not match the query. A malformed rule fails
  the search. Source rules apply across the collection, including when a
  compound filter restricts the result to one tenant.
- FerretDB buffers rules that can match the query and sorts the selected
  alternatives by their analyzed tokens. With `allowDiskUse: true`, each
  buffer can spill separately above an estimated 100 MiB. On disk, the
  stage looks up alternatives by their first word and skips duplicate
  mappings. With `allowDiskUse: false`, exceeding a buffer limit returns
  a memory-limit error. Query positions and the rule currently being
  analyzed still use memory.

### Match spelling variants

Pass `fuzzy: {}` inside `text` for the [MongoDB Search defaults](https://www.mongodb.com/docs/search/query/operators-collectors/text/).
This example allows one edit after the first two characters, so `aplpe`
can match `apple` by swapping adjacent letters.

```javascript
db.articles.aggregate([
  { $search: { text: {
    path: "title", query: "aplpe",
    fuzzy: { maxEdits: 1, prefixLength: 2, maxExpansions: 10 }
  } } }
]);
```

The local matcher counts insertions, deletions, substitutions and adjacent
transpositions in Unicode code points. `maxEdits` accepts 1 or 2 and defaults
to 2. `prefixLength` defaults to 0. Edits must be fewer than the shorter
term's length. Each query term keeps up to `maxExpansions` distinct variants
(default 50), including exact matches. FerretDB favors smaller edit distances
relative to the shorter length, breaking ties lexically. This similarity
also weights term frequencies.

With `lucene.ukrainian`, one word can have multiple dictionary forms
(lemmas). Fuzzy expansion selects variants for each lemma. With
`matchCriteria: "all"`, each query word needs a match for at least one of
its lemmas. For example, this query matches `книги Києва` despite the
misspelling in the first word and the inflection of the second.

```javascript
db.articles.aggregate([{ $search: {
  index: "words",
  text: {
    path: "body", query: "книгх Київ", matchCriteria: "all",
    fuzzy: { maxEdits: 1, prefixLength: 2 }
  }
} }])
```

For each query word, the highest similarity at a document position
contributes once to the score. Repeated occurrences at different
positions contribute separately. Field length counts each source word
once regardless of its number of lemmas.

Fuzzy queries buffer the input, including for counts, then replay it to
apply the selected variants. Input documents can spill with `allowDiskUse`.
When the expansion dictionary exceeds an estimated 100 MiB, FerretDB
sorts batches on disk by query term, similarity and spelling. The merge
counts duplicate variants only once. During replay, FerretDB recomputes
similarity against the cutoff for each term. This can take more CPU than
an in-memory lookup. Pass `allowDiskUse: false` to return a memory-limit
error when any buffer exceeds its limit.

Expansion selection spans the
collection before compound filters, so terms outside a tenant can affect
which variants qualify.

### Metadata in later stages

The [`$$SEARCH_META` variable](https://www.mongodb.com/docs/search/query/aggregation-stages/search/)
holds the original search count across `$group`, `$replaceWith`, `$count` and
`$facet`. For example, return a page and the total even when the page is empty.

```javascript
db.articles.aggregate([
  { $search: {
    text: { path: "title", query: "release" },
    count: { type: "total" }
  } },
  { $facet: { page: [{ $skip: 10 }, { $limit: 10 }] } },
  { $set: { total: "$$SEARCH_META.count.total" } }
]);
```

Project per-hit scores before grouping if you need them later. The count
belongs to the pipeline and does not give a new group its own hit score.
Copy the count into a field before `$lookup` or `$unionWith` if you need it
afterward. Each facet branch has its own scope. Using `$$SEARCH_META` without
a preceding `$search`, after either boundary, or after `$searchMeta` raises
an error even on empty input. Read the count document directly when using
`$searchMeta`.


A [fusion pipeline](vector-search.md) can use a text branch alongside a
vector branch in `$rankFusion` or `$scoreFusion`. Read the combined result
with `{ $meta: "score" }`. Individual search counts stay in their branch.
