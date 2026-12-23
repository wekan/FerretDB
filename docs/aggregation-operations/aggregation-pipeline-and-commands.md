---
sidebar_position: 1
---

# Aggregation pipeline and commands

## Nested fields in find projections

Use a nested document to include or exclude fields inside an embedded
document. These queries both return `profile.name` and omit `_id`.

```js
db.users.find({}, { _id: 0, profile: { name: 1 } })
db.users.find({}, { _id: 0, 'profile.name': 1 })
```

A projection of `{profile: {phone: 0}}` omits `phone` and keeps the
remaining fields. If `profile` contains an array of embedded documents,
the inclusion or exclusion applies to each embedded document.

## Converting pairs to a document

`$arrayToObject` accepts an array of two-element arrays or an array of
documents with exactly the fields `k` and `v`. Each input array must use
one format throughout. Different documents in the same pipeline can
use different formats.

```javascript
db.readings.aggregate([
  { $project: { measurements: { $arrayToObject: "$pairs" } } }
])
```

For `pairs: [["temp", 18], ["unit", "C"], ["temp", 19]]`, the result is
`measurements: { temp: 19, unit: "C" }`. Repeated keys keep their original
position and take the last value. Keys must be strings without embedded
null bytes. Dots and leading dollar signs are literal parts of the key.
An empty array produces `{}`. A null or missing input returns null.

## Field references in expressions

Aggregation expressions and computed find projections validate field paths
before evaluating a conditional branch. For example,
`{ $cond: [true, 1, "$user..name"] }` fails with 15998 even on empty input.
Use `{ $literal: "$user..name" }` to return the string itself.

A reference can contain up to 199 field components. The implicit
`CURRENT` in `$user.name` or the explicit variable in `$$ROOT.user.name`
occupies one of the 200 path components. A trailing dot raises 40353
and an embedded NUL raises 16411. A component starting with `$` raises
16410 unless MongoDB permits that name, as in `$link.$ref`.
An undefined variable raises 17276 before its suffix is checked.

## When aggregation projections evaluate expressions

`$project` checks expression syntax before reading documents. Field-dependent
expressions run on the documents that reach the stage. For example, this
projection returns `{ result: 2 }` for `{ enabled: true, key: 4 }` and `{ result: 0 }` for
`{ enabled: false, key: "disabled" }`.

```javascript
{ $project: { _id: 0, result: { $cond: ["$enabled", { $divide: ["$key", 2] }, 0] } } }
```

The division runs only for enabled documents. With no matching documents,
there is no division. A constant division by zero can still fail during
optimization, even in an unused branch. A bare `"$"` is an invalid field
path (16872). Use `{ $literal: "$" }` for a literal dollar sign.

## Minimum, maximum and sum expressions

In `$project`, multi-operand `$min`, `$max` and `$sum` expressions combine
constants after field-dependent operands. Field references keep their
relative order. When values compare equal, `$min` and `$max` keep the
first value in that order. For example, if `score` is a BSON int equal
to 3, `{ $min: [NumberLong("3"), "$score"] }` returns the BSON int.
Grouping can also affect floating-point rounding in `$sum`.

Nested multi-operand calls to the same operator are flattened. A call
with one operand still traverses one array level. For a document with
`scores: [5, 6]`, `{ $sum: [{ $sum: "$scores" }, 3] }` returns 14.
Using `{ $sum: ["$scores", 3] }` returns 3 because a multi-operand
sum ignores array values. These rules describe expressions. A `$group`
accumulator processes its input across documents.

## Arithmetic and bitwise operands

In a mixed expression, `$add` and `$multiply` combine two or more leading
constants before reading documents. They preserve the order of the remaining
operands because regrouping can change rounding or overflow. Each nested
arithmetic expression has its own leading group.

For example, `{ $add: [1, "bad", "$price"] }` raises error 14 even when
no documents match. In `{ $add: ["$price", 1, "bad"] }` the invalid string
is reached only when a document supplies a non-null numeric or date value.

The bitwise expressions `$bitAnd`, `$bitOr` and `$bitXor` combine constants
even when field references separate them. Nested calls to the same operator
participate in that grouping. For example, `{ $bitOr: [1, "$flags", 4] }`
evaluates like `{ $bitOr: ["$flags", 5] }`. Field references keep their
relative order and precede the constant group. Each group stops at the
first null or missing value. A single constant in a mixed expression is
checked at runtime.

## String and array concatenation

The `$concat` and `$concatArrays` expressions combine adjacent constants
before reading documents. Nested calls to the same operator can expose
more adjacent constants. Field references keep their original positions.

For example, `{ $concat: [1, "x", "$name"] }` fails with error 16702 even
when a preceding `$match` returns no rows. In `{ $concat: [1, "$name", "x"] }`,
the field separates the constants, so the error occurs only if a row reaches
the expression. The corresponding array expressions use error 28664 for a
non-array operand. Within a constant group or at runtime, evaluation stops
at the first null or missing value and returns null.

## Set union and intersection

In a projection, FerretDB flattens nested calls to the same set operator
and combines constant operands before reading documents. Field-dependent
operands keep their relative order and run before the combined constant.

```javascript
db.orders.aggregate([
  { $project: {
    tags: { $setUnion: [["new"], "$tags", ["priority"]] },
    shared: { $setIntersection: ["$tags", "$allowed", ["priority"]] }
  } }
])
```

The first expression combines the two constant arrays once. Both expressions
reuse sorted comparison keys for the constant array when processing each
order. FerretDB keeps the original BSON value alongside each key. For
example, under English collation at strength 2, if `tags` contains
`"Priority"`, the union retains that spelling when it encounters the
constant `"priority"`. If `tags` is null, the result is null. A single invalid constant operand in a mixed
expression can be skipped when a field is null. Two constants evaluated
together can raise a type error even when no documents match.

## Set difference

`$setDifference` returns the distinct elements of the first array that
are absent from the second. Nested arrays count as whole elements.

```javascript
db.orders.aggregate([
  { $project: { remaining: { $setDifference: ["$items", "$removed"] } } }
])
```

With `items: ["Z", "B", "A", "Z"]` and `removed: ["B"]`, FerretDB returns
`["Z", "A"]`. FerretDB keeps the first surviving occurrence in input
order, including its original spelling when the collation treats two
strings as equal. Use `$sortArray` if the application requires sorted output.

For a fixed exclusion list, use a literal array in the second position.

```javascript
db.orders.aggregate([
  { $project: { remaining: { $setDifference: ["$items", ["B", "C"]] } } }
], { collation: { locale: "en", strength: 2 } })
```

FerretDB prepares the exclusion keys once for this collation. An order
with `items: ["Z", "b", "A", "z", "C"]` returns `["Z", "A"]`. A
document-dependent exclusion list such as `"$removed"` is evaluated for
each order.

Both expressions run before type checks. A null, missing or undefined
operand makes the result null. An error evaluating the second expression
still reaches the caller when the first operand is null.

## Array slices

```javascript
db.orders.aggregate([
  { $project: {
    recent: { $slice: ["$items", -2] },
    page: { $slice: ["$items", "$offset", 10] }
  } }
])
```

With two arguments, a negative count takes elements from the end and
zero returns an empty array. With three arguments, a negative position
counts from the end and the count must be positive. Both positions and
counts must be exact signed 32-bit integers. Decimal128 `2.00` qualifies.

At runtime, FerretDB evaluates the first two arguments before checking
whether either is null or missing. Either condition returns null. After
validating the array and position, FerretDB evaluates the optional count,
which also returns null if missing or null. Constant expressions can
raise errors during optimization even on an empty collection.

## First and last array elements

In a projection, `$first` and `$last` select an element from the array
in each input document.

```js
db.playlists.aggregate([
  { $project: { firstTrack: { $first: "$tracks" }, lastTrack: { $last: "$tracks" } } }
])
```

A missing or null array produces null. An empty array omits the output
field. In a `$group` accumulator, these operators select the expression value
from the first or last document in the group.

## Computed fields in find projections

Use supported aggregation expressions as values for output fields in `find()` projections:

```js
db.sales.find(
  {},
  { _id: 0, category: 1, total: { $sum: ['$price', '$shipping'] }, report: { $literal: 1 } }
)
```

The expression reads `price` and `shipping` from the input document.
A standalone field reference such as `label: '$category'` omits the output
field if the referenced field is missing. Use `$literal` to return a constant
number or boolean.

Dotted output paths and nested projection syntax can both add computed
fields inside an embedded document. If `items` is an array, the expression
is evaluated against the whole input document and its result is assigned
to each element.

```js
db.sales.find({}, { 'items.name': 1, 'items.currency': '$currency' })
db.sales.find({}, { items: { name: 1, currency: '$currency' } })
```

FerretDB checks nested operators before reading query results. An unknown
operator is an error even if the filter matches zero documents. Wrap a constant
array or document in `$literal` to return it verbatim, including dollar-prefixed
keys such as `{ $literal: [{ $example: 1 }] }`.

A constant arithmetic expression such as `{ $divide: [1, 0] }` returns
an error while preparing a `find` projection, even if the filter matches
zero documents. An expression such as `{ $divide: ['$price', 0] }`
depends on the input document and is evaluated only for matching documents.

Local variables introduced by `$let`, `$map`, `$filter`, and `$reduce`
are available in their expression bodies. Inputs and initializers can refer
to variables from an enclosing expression. For example, a `$map` alias
introduced by `as: 'item'` is available as `$$item` in `in`. Aggregation
validates references before reading documents, including in unused
expression branches and nested lookup, facet, and union pipelines.

The `find` command also accepts `let` bindings shared by its filter and
projection. The bindings are evaluated once before any document is read
and remain available in subsequent cursor batches.

```js
db.runCommand({
  find: 'sales',
  let: { minimum: 100, currency: 'EUR' },
  filter: { $expr: { $gte: ['$price', '$$minimum'] } },
  projection: { price: 1, currency: '$$currency' }
})
```

In a `find` command, `$$NOW` returns the same BSON datetime in the
`$expr` filter and computed projection. The value stays fixed for the cursor,
including across `getMore` calls. MongoDB 8.0.40 reports an error for
`$$NOW` in a command `let` initializer, and FerretDB matches that behavior.

With single-member replica-set mode enabled (`FERRETDB_REPL_SET_NAME`),
`$$CLUSTER_TIME` returns a BSON timestamp. For example, this projection
returns both the logical timestamp and the command's wall-clock date.

```js
db.sales.aggregate([
  { $project: { logicalTime: '$$CLUSTER_TIME', wallTime: '$$NOW' } }
])
```

The timestamp stays fixed across documents, nested pipelines, and cursor
batches. It is also available in `find` filters using `$expr`, computed
projections, update pipelines, and `$expr` filters on `update`,
`findAndModify`, and `delete`. A dotted path below the timestamp resolves
to a missing value. Use `$literal` to return the variable name as text.

The clock is local to the running FerretDB handler and shared with
`replSetGetStatus`. It can reset on restart. It provides no causal snapshot
guarantee across servers. Use change stream resume tokens for reconnects.

Standalone servers reject `$$CLUSTER_TIME` with error 51144. Command
`let` initializers and legacy `count` and `distinct` expressions reject
both command time variables with that error, even in replica-set mode.

Rebind `$$CURRENT` in a `$let` body to read fields from another value.
In this example, `$name` and `$$CURRENT.name` both read from `profile`,
while `$$ROOT._id` still reads the original document.

```js
db.users.find({}, {
  details: {
    $let: {
      vars: { CURRENT: '$profile' },
      in: { name: '$name', id: '$$ROOT._id' }
    }
  }
})
```

For a missing field referenced through a rebound variable, `$type` returns
`"missing"`. A computed output field with that missing value is omitted,
while an explicit BSON null stays in the output. An expression array uses
a null placeholder to keep the missing element's position.

The selected branch of `$cond` or `$switch` can also return a missing
value. A computed field assigned that result is omitted. `$ifNull` skips
missing and null inputs, and its final replacement expression can return
a missing value of its own.

## Decimal128 substring bounds

`$substrBytes` and its alias `$substr` round Decimal128 start and length
arguments to the nearest integer, choosing the even integer on a tie.
They truncate doubles toward zero. For example, in mongosh,
`{ $substrBytes: ["abcd", NumberDecimal("1.5"), 1] }` returns `"c"`,
while a double start of `1.5` returns `"b"`. The resulting byte range
must still respect UTF-8 boundaries.

`$substrCP` counts Unicode code points and requires exact nonnegative
32-bit integers. For example, `{ $substrCP: ["éa", NumberDecimal("1.00"), 1] }`
returns `"a"`. Fractional or out-of-range values raise 34451 for the
start and 34453 for the length.

For nonfinite Decimal128 byte bounds or values that round outside the
signed 64-bit range, FerretDB follows MongoDB 8.0. A start raises 50752
and a length selects the rest of the string. MongoDB 9.0.9 raises 31109
for either argument.

## Legacy Symbols in string expressions

`$toUpper`, `$toLower`, `$strcasecmp`, `$substrBytes` and `$substrCP`
accept BSON Symbols and Decimal128 values. For example, if `label` holds
the Symbol `AbC`, `{ $toLower: "$label" }` returns the string `"abc"`.
Substring expressions preserve the trailing zeros in Decimal128 text
such as `1.2300`.

FerretDB follows MongoDB 8.0 for a scalar Symbol. `$toString` raises
conversion error 241, while MongoDB 9.0 returns the text. Use `$convert`
with `onError` to supply a fallback. A Symbol converts to Boolean true,
even when empty. A numeric-looking Symbol such as `123` still fails
numeric conversion. Date and ObjectId conversions also raise error 241.
String-only operators such as `$concat`, `$strLenCP`, `$trim`, `$split`,
`$indexOfCP` and `$regexMatch` reject Symbols.

### Legacy BSON values inside arrays and documents

Container conversion uses the newer string representation tested against
MongoDB 9.0. For a field `label` containing the Symbol `AbC`,
`{ $toString: { labels: ["$label"] } }` returns the text
`{"labels":["AbC"]}`. This works for stored values and constant expressions.

Nested JavaScript renders as quoted source text. Undefined becomes
`null`, and MinKey and MaxKey become `"MinKey"` and `"MaxKey"`.
DBPointer and Code with Scope become quoted `DBRef(...)` and
`CodeWScope(...)` strings. The scope preserves BSON field order.
These strings are for display and lose the original BSON type information.

Values inside the scope document follow MongoDB 9.0 display rules.
The limits below affect the rendered text only. Stored BSON stays intact.

| Scope value | When shortened | Displayed prefix before `...` |
| --- | --- | --- |
| String or Symbol | 160 bytes or more | 150 bytes |
| JavaScript | 80 bytes or more | 70 bytes |
| Binary | More than 80 bytes | 70 bytes in hexadecimal |

A cut through a UTF-8 character produces a replacement escape in the
outer JSON string. A 16-byte binary value with subtype 4 displays as
`UUID("61626364-6566-6768-696a-6b6c6d6e6f70")` for the bytes of
`abcdefghijklmnop`. Decimal128 retains trailing zeros. Scope doubles
use up to 16 significant digits and display nonfinite values as
`nan`, `inf`, and `-inf`.

## Conditional branches with `$switch`

Use a nonempty `branches` array. Each branch requires exactly `case` and
`then`. The first truthy case wins. Supply a `default` for unmatched rows.

```javascript
db.orders.aggregate([
  { $project: { status: { $switch: {
    branches: [
      { case: "$cancelled", then: "cancelled" },
      { case: "$paid", then: "paid" }
    ],
    default: "pending"
  } } } }
])
```

FerretDB checks syntax in every branch, including unreachable ones.
Constant folding skips the result of a constant false case and stops at
the first constant true case. A constant `default` expression can fail
during optimization even if a branch always matches.

Without a default, all constant false cases cause error 40069 even on an
empty collection. If matching depends on document fields, error 40066
occurs only when a document reaches the end without a match.

## Removing a nested field with `$set` or `$addFields`

A dotted assignment creates its parent objects even when the expression
returns a missing field or `$$REMOVE`. Only the leaf is removed. An explicit
`null` stores a BSON null at the leaf.

```js
db.contacts.updateOne(
  { _id: 1 },
  [{ $set: { "phones.extension": "$$REMOVE" } }]
)
```

For `phones: [{ number: "123", extension: "4" }, null, [7]]`, this leaves
`phones: [{ number: "123" }, {}, [{}]]`. If `phones` was absent, it becomes
`{}`. A change stream update description reports the created parent in
`updatedFields`. Repeating the same update leaves the document unchanged.

For a nonempty array, the pipeline evaluates the expression separately for
each destination element. For example, `{ $set: { "phones.sample": { $rand: {} } } }`
draws a new value for each phone. A reference such as `$phones.number`
still reads the original document. Empty arrays retain their shape and
skip document-dependent expressions.

## Current user roles

Local connections expose the [`$$USER_ROLES` system variable](https://www.mongodb.com/docs/manual/reference/aggregation-variables/)
in aggregation expressions, computed find projections, `$expr` filters
and pipeline updates, including `findAndModify`.

```js
db.sales.aggregate([
  { $project: { roles: '$$USER_ROLES', names: '$$USER_ROLES.role' } }
])
```

Both projected fields return `[]`. Local `createUser` and `updateUser`
accept only empty MongoDB role lists. This matches the empty
`authInfo.authenticatedUserRoles` array from `connectionStatus`.
The variable does not describe SQL grants or enforce access control.
Do not use it to authorize users or isolate tenants in local deployments.

Command-level `let` initializers and legacy `count` and `distinct` expressions
reject the variable with error 51144. Use `{ $literal: '$$USER_ROLES' }`
to return the variable name as text.

## Timestamps in write commands

Use `$$NOW` in `$expr` filters for `update`, `findAndModify`, and `delete`,
and in update pipelines. All operations in a single write command share one
BSON datetime.

```js
db.sales.updateMany(
  { $expr: { $lte: ['$saleDate', '$$NOW'] } },
  [{ $set: { reviewedAt: '$$NOW' } }]
)
```

The `delete` command also accepts command-level `let` bindings for its
`$expr` filters.

## Nested arrays

FerretDB stores arrays that contain other arrays. Numeric path components
address individual elements, and array equality can match either the entire
field or an array stored directly in it.

```js
db.samples.insertOne({ _id: 1, rows: [[1, 2], [3, 4]] })
db.samples.find({ rows: [1, 2] })
db.samples.updateOne({ _id: 1 }, { $inc: { 'rows.$[].$[]': 1 } })
```

## Aggregation pipelines

Aggregation prepares supported constant expressions before processing
documents. For example, a `$project` stage containing
`{ value: { $divide: [1, 0] } }` reports an error even if an earlier
`$match` returns no documents. A `$lookup` prepares its foreign pipeline
when an outer document reaches the stage and its local variables are bound.

Constant arguments to `$indexOfBytes`, `$indexOfCP`, `$substr`,
`$substrBytes`, and `$substrCP` are folded in find and aggregation
projections. An error that depends on their result can surface even when
the query matches no documents. `$replaceOne` and `$replaceAll` still
evaluate per document when their arguments are constant.

Constant array operands are folded for operators including `$indexOfArray`,
`$in`, `$range`, `$setDifference`, `$setIntersection`, `$setIsSubset`, and
`$setUnion`. Constant `$setEquals`, `$zip`, and `$sortArray` expressions
evaluate when a document reaches the projection. FerretDB checks the estimated
`$range` allocation against a 100 MiB limit before generating values.

For example, `{ $project: { sequence: { $range: ["$lo", "$hi", "$step"] } } }`
produces `sequence: [1, 3, 5]` for `{ lo: 1, hi: 6, step: 2 }`.
The end is exclusive. A negative step generates a descending sequence.
FerretDB checks the start, end and step in order for each document. If
no rows match, a field-dependent range such as `{ $range: ["$lo", 5, 0] }`
does not raise a zero-step error. A fully constant `{ $range: [1, 5, 0] }`
raises 34449 even on empty input.

`$indexOfArray` validates a constant input before reading documents, even
when the search value or bounds refer to fields. A null input returns null.
Bounds must be nonnegative integral 32-bit values. The search compares whole
array elements, so a scalar matches a scalar element and a nested array
matches an equal array.

A missing search value matches legacy BSON undefined in `$in` and
`$indexOfArray`. It differs from null. This includes a value produced by
`$$REMOVE` or an out-of-bounds `$arrayElemAt`. A missing field inside
an array expression becomes a null element.

```javascript
db.items.aggregate([
  { $project: {
    matchesNull: { $in: ["$code", [null]] },
    position: { $indexOfArray: [[null], "$code"] }
  } }
])
```

With no `code` field, the results are `false` and `-1`. With
`code: null`, they are `true` and `0`.

`$zip` validates its options before processing documents. Supply an array of
expressions in `inputs`. Each expression should produce an array. A null or
missing input returns null. By default the output stops at the shortest input.
With `useLongestLength: true`, shorter inputs are padded with null or with the
corresponding expression in `defaults`. A nonempty `defaults` array must have
one expression per input. The defaults are evaluated only for rows that need
padding.

```js
db.samples.aggregate([
  { $project: {
    pairs: { $zip: {
      inputs: ['$labels', '$values'],
      useLongestLength: true,
      defaults: ['$fallbackLabel', 0]
    } }
  } }
])
```

`$getField` accepts a computed string as its field name. It looks up the
resulting key directly, so a period in the name is part of the key. Use
`$literal` for names beginning with a dollar sign. The shorthand uses the
current document. The option document requires both `field` and `input`.

```js
db.samples.aggregate([
  { $project: {
    selected: { $getField: { field: '$selectedKey', input: '$measurements' } }
  } }
])
```

As in MongoDB 8.0.40, a missing key, missing input, or scalar input gives a
missing result. An explicit null input gives BSON null. A projection omits a
missing result, and `$type` reports it as `"missing"`.

`$setField` and `$unsetField` modify an exact key in an input object. Their
`field` option requires a constant string. Use `$literal` for keys starting
with a dollar sign. A null or missing input returns null. A missing value or
`$$REMOVE` removes the key, while an explicit null value stores BSON null.

BSON keys cannot contain a NUL byte. For example, looking up
`"a\u0000b"` with `$getField` returns a missing result, even if the
object contains a key named `a`. Both `$setField` and `$unsetField`
reject that name with error 9534700, including inside `$literal`.

All three operators check nested expression syntax in the order the
options appear, even on empty input. Evaluation waits for a document.
For example, a null `$setField` input skips evaluation of `value`, but
an unknown operator in `value` still fails during parsing.

```js
db.samples.aggregate([
  { $project: {
    cleaned: { $unsetField: { field: 'legacy.label', input: '$measurements' } }
  } }
])
```

In an aggregation pipeline, `$$NOW` is set once for the command.
Stages such as `$documents`, `$match`, and `$project` share that value
with nested pipelines and later cursor batches. Dotted paths such as
`$$NOW.field` resolve to a missing value. Using `$$NOW` in a command
`let` initializer returns error `51144`.

```js
db.sales.aggregate([
  { $match: { $expr: { $lte: ['$saleDate', '$$NOW'] } } },
  { $project: { price: 1, reportedAt: '$$NOW' } }
])
```

Aggregation operations involve performing various operations on a large number of data records, such as data grouping, sorting, restructuring, or modifying.
These operations pass through one or more stages, which make up a pipeline.

![aggregation stages](/img/docs/aggregation-stages.jpg)

Each stage acts upon the returned documents of the previous stage, starting with the input documents.
As shown above, the documents pass through the pipeline with the result of the previous stage acting as input for the next stage, going from `$match` => `$group` => `$sort` stage.

For example, insert the following documents in a `sales` collection:

```js
db.sales.insertMany([
  { _id: 1, category: 'Electronics', price: 1000 },
  { _id: 2, category: 'Electronics', price: 800 },
  { _id: 3, category: 'Clothing', price: 30 },
  { _id: 4, category: 'Clothing', price: 50 },
  { _id: 5, category: 'Home', price: 1500 },
  { _id: 6, category: 'Home', price: 1200 },
  { _id: 7, category: 'Books', price: 20 },
  { _id: 8, category: 'Books', price: 40 }
])
```

A typical aggregation pipeline would look like this:

```js
db.sales.aggregate([
  { $match: { category: { $ne: 'Electronics' } } },
  {
    $group: {
      _id: '$category',
      totalPrice: { $sum: '$price' },
      productCount: { $sum: 1 }
    }
  },
  { $sort: { totalPrice: -1 } }
])
```

In the pipeline, the complex query is broken down into separate stages where the record goes through a series of transformations until it finally produces the desired result.
First, the `$match` stage filters out all documents where the `category` field is not `Electronics`.
Then, the `$group` stage groups the documents by their `category` and calculates the total price and product count for each of those category.
Finally, the `$sort` stage sorts the documents by the `totalPrice` field in descending order.

So the above aggregation pipeline operation would return the following result:

```json5
[
  { _id: 'Home', totalPrice: 2700, productCount: 2 },
  { _id: 'Clothing', totalPrice: 80, productCount: 2 },
  { _id: 'Books', totalPrice: 60, productCount: 2 }
]
```

This section of the documentation will focus on [`aggregate` command](#aggregate-command), [aggregation stages](aggregation-stages.md), and aggregation operators.

## `aggregate` command

The aggregation command `aggregate` is a top-level command used for aggregating data across various pipeline stages.

The command is used for performing aggregation operations on a collection and lets you specify aggregation operations in a pipeline consisting of one or more stages and operators for transforming and analyzing data, such as grouping, filtering, sorting, projecting, and calculating aggregates.

Pass command-level constants through the aggregate `let` option and
reference them as `$$name` in pipeline expressions. A `$match` uses
`$expr` to access these variables. Bindings remain available across
cursor batches, and a `$lookup.let` variable can shadow a command
variable inside its foreign pipeline.

```js
// Aggregation pipeline to perform aggregation operations on a collection
db.collection.aggregate([
  // Stage 1: Matching documents based on a specific field and value
  { $match: { field: value } },
  // Stage 2: Grouping documents by the "category" field and calculating the sum of the "quantity" field
  { $group: { _id: '$category', total: { $sum: '$quantity' } } }
])
```

### Mixed Decimal128 sums and averages

When a numeric input is Decimal128, `$sum` and `$avg` return Decimal128.
A double contributes its binary floating-point value. For example, run
this projection on a collection with at least one document in mongosh.

```javascript
const values = [NumberDecimal("2"), 1.1, 2.2];
db.samples.aggregate([
  { $limit: 1 },
  { $project: {
    _id: 0,
    sum: { $sum: { $literal: values } },
    avg: { $avg: { $literal: values } }
  } }
]);
```

The sum is `5.300000000000000266453525910037570` and the average is
`1.766666666666666755484508636679190`. The final zeros are part of the BSON
Decimal128 representation. The same values in separate documents give
these results with `$group` and an unbounded `$setWindowFields` window.
Use `NumberDecimal("1.1")` and `NumberDecimal("2.2")` for exact decimal inputs.

### Decimal128 angles

`$sin`, `$cos` and `$tan` take radians. Decimal128 inputs return
Decimal128 results. Near a pole of the tangent function, changing
the last digit of the input can change the sign of the result.
Pass the angle as a string to `Decimal128()` to preserve those digits.

```javascript
db.points.aggregate([
  { $project: {
    below: { $tan: Decimal128("1.570796326794896619231321691639751") },
    above: { $tan: Decimal128("1.570796326794896619231321691639752") }
  } }
])
```

The two inputs straddle π/2. The first returns
`2261938930836633226244288822199802` and the second returns
`-1792431373312990339055441025239162`.

FerretDB reduces large angles to a quadrant and a small remainder
before rounding the trigonometric calculation at binary128 precision.
The regression suite checks 90 results against MongoDB 8.0.40 and
9.0.9, including the largest finite Decimal128 input. Other inputs
may still differ in the last digit.

### Decimal128 inverse trigonometric functions

`$asin`, `$acos`, `$atan` and `$atan2` return angles in radians.
For `$atan2`, pass the vertical coordinate first. If either coordinate
is Decimal128, the result is Decimal128.

```javascript
db.points.aggregate([
  { $project: { angle: { $atan2: ["$y", "$x"] } } }
])
```

With Decimal128 coordinates, `y = 1` and `x = -1` produce
`2.356194490192344928846982537459627`. For positive `x` and
`|y/x| < 1E-36`, the result preserves the Decimal128 quotient.
At the threshold, the intermediate binary128 rounding can affect
the last digit. For example, `y = 1E-36` and `x = 1` produce
`9.999999999999999999999999999999999E-37`.

For `$asin` and `$acos`, use inputs from −1 through 1.
Above an absolute input of 0.7, FerretDB computes the difference
between one and the squared input before converting to binary128.
This preserves precision near both endpoints. The regression suite
checks 113 results against MongoDB 8.0.40 and 9.0.9. Other inputs
may still differ in the last digit.

### Decimal128 hyperbolic rounding

Use Decimal128 inputs to keep the result in Decimal128. For example,
this projection computes the hyperbolic tangent of one half and the
inverse hyperbolic tangent of negative one half.

```javascript
db.readings.aggregate([
  { $project: {
    tangent: { $tanh: Decimal128("0.5") },
    inverse: { $atanh: Decimal128("-0.5") }
  } }
])
```

| Expression | Decimal128 result |
| --- | --- |
| `$tanh(0.5)` | `0.4621171572600097585023184836436726` |
| `$atanh(-0.5)` | `-0.5493061443340548456976226184612628` |
| `$sinh(-10)` | `-11013.23287470339337723652455484637` |
| `$cosh(14150)` | `9.244617257381687763023063770892395E+6144` |

For large inputs, FerretDB scales the exponential so the intermediate
calculation can exceed the Decimal128 range while the final result
remains finite. The regression suite checks 77 reference values against
MongoDB 8.0.40 and 9.0.9. Other inputs may still differ in the last digit.

### Decimal128 inverse hyperbolic rounding

For `$acosh` inputs between 1 and 1.03125, FerretDB computes the
difference between the squared input and one before rounding to
Decimal128. This preserves small offsets from one. At 1.03125 and
above, the calculation switches to a binary128 intermediate.
For large decimal exponents, both `$acosh` and `$asinh` compute the
logarithm of the coefficient separately from the exponent term.

| Expression | Decimal128 result |
| --- | --- |
| `$acosh(1.000000000000000000000000000000001)` | `4.472135954999579392818347337462552E-17` |
| `$acosh(1.03125)` | `0.2493534938428854878514390754100189` |
| `$asinh(-1E+35)` | `-81.28362543535154425004693303541093` |

These examples use Decimal128 operands. Pass them as strings to
`Decimal128()` in the shell to avoid losing precision before the query
reaches the server. The regression suite checks 55 values against MongoDB
8.0.40 and 9.0.9. Last-digit agreement outside tested inputs is unverified.

### Tiny Decimal128 inputs to asinh

For very small Decimal128 inputs, `$asinh` rounds through binary128
before returning a Decimal128 result. Binary128 has a narrower exponent
range. Near zero, its representable values are spaced by 2⁻¹⁶⁴⁹⁴.
The sign survives rounding to zero.

```javascript
db.readings.aggregate([
  { $project: { result: { $asinh: Decimal128("1E-4965") } } }
])
```

| Decimal128 input | Decimal128 result |
| --- | --- |
| `1E-4965` | `1.295035023887605022184887791645529E-4965` |
| `4E-4966` | `6.475175119438025110924438958227647E-4966` |
| `-1E-4966` | `-0` |
| `-0` | `-0E-6176` |

### Decimal128 power rounding

Use Decimal128 strings for both operands to preserve the input digits.
For example, the following projection returns
`Decimal128("40.01877838444152712136334668719346")` for each input row.

```javascript
db.readings.aggregate([
  { $project: {
    result: { $pow: [
      Decimal128("1.00000000368934881"),
      Decimal128("1000000000.1")
    ] }
  } }
])
```

With a base near one, a large exponent magnifies small rounding
differences in the logarithm. FerretDB computes a separate correction
and rounds the intermediate exponential at binary128 precision.
For very small results, fewer than 34 significant digits may fit.
For example, raising Decimal128 `7` to Decimal128 `-7269.0974409269`
returns `7.94328234773180183210981121183602E-6144`.

The regression suite compares 70 exact Decimal128 results with MongoDB
8.0.40 and 9.0.9, including values on both sides of the near-one
transition. Last-digit agreement outside these cases is unverified.

### Array selection expressions

In aggregation and update pipelines, use `$firstN` and `$lastN` to select
elements in their original order. Use `$minN` or `$maxN` to select values in
ascending or descending BSON order. The latter two skip nulls.

Each expression accepts `{ input: <array expression>, n: <count expression> }`.
The count must resolve to a positive integer. In projections, groups and
windows, FerretDB checks each option and its nested expression in BSON
field order before checking for missing options. For example, an unknown
operator in `input` takes precedence over a missing `n`. In projections,
evaluation of both operands waits for a document to reach the expression.

For example, an update pipeline
can store a preview per document using its own `previewSize` field.

```javascript
db.items.updateMany({}, [
  { $set: { preview: { $firstN: { input: "$items", n: "$previewSize" } } } }
])
```

The same names also work as accumulators in `$group`, `$bucket`, and
`$bucketAuto`, and as window functions in `$setWindowFields`. In these
contexts, `input` is evaluated against each document to select values
across a group, bucket, or window. `$firstN` and `$lastN` treat missing
inputs as null, while `$minN` and `$maxN` skip them. Set an explicit sort
order for positional results.

In `$group`, `n` can reference fields of an object-valued group key, as in
`_id: { size: "$previewSize" }` with `n: "$size"`. Windows take a constant
count and support document bounds, range bounds, and the default full
partition.

When both operands contain constant errors, `$group` optimizes `n` before
`input`. Windows optimize `input` first. The order of the fields in the
specification does not change this behavior. An invalid constant group
count fails even when no documents match (7548606). A count derived from
the group key is checked when the group exists (7548607). Window counts
are evaluated without a source document, so a field path such as `$size`
cannot supply a per-row count.

FerretDB follows MongoDB 8.0.40 for fractional group counts. For example,
`n: 1.2` fails for all four operators on an empty input. MongoDB 9.0.9
returned an empty result for `$firstN` and `$lastN` in that case.

#### Decimal128 group counts

For `$firstN`, `$lastN`, `$minN`, `$maxN`, `$topN` and `$bottomN`,
FerretDB follows MongoDB 8.0.40 slot-based execution. Constant counts
and counts read from a group key must be exact positive integers through
`9223372036854775807`. For example, Decimal128 `2.00` is valid and
`1.00000000000000000001` fails even though both the latter value and
`1` convert to the same double.

In local comparisons, MongoDB 8.0.40 classic execution accepted that
near-integer fraction and rejected the maximum Decimal128 count.
MongoDB 9.0.9 accepted constant Decimal128 `1.49` as one but rejected
`1.5` for the first, last, top and bottom operators on both engines.
The slot-based engine rejected both fractions for `$minN`, `$maxN` and
all six operators with counts read from a group key.

### Nested window outputs

Use dotted output names in `$setWindowFields` to store several results
in the same object. Each expression reads the original input rows.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { time: 1 },
    output: {
      "stats.position": { $rank: {} },
      "stats.peak": { $max: "$temperature" }
    }
  } }
])
```

Other fields in `stats` survive. A missing or scalar parent becomes an
object. If the parent is an array, the assignment applies to each element
and preserves nested arrays. A numeric path component is a field name.
Specifying both `stats` and `stats.peak` in one output fails with error
6307900 in either order.

### Window partition keys

In `$setWindowFields`, a missing `partitionBy` field and an explicit
null value share a partition. String keys use the operation's collation.
For example, with `{locale: "en", strength: 1}`, teams named "Á" and
"a" share a rank sequence. FerretDB orders partitions by their BSON
comparison keys and applies `sortBy` inside each partition. Use a final
`$sort` when the client requires a particular output order.

A partition expression that returns an array fails with error 14.
This includes dotted paths that traverse arrays. A document containing
an array is a valid key. For example, use `partitionBy: {tags: "$tags"}`
to group by the complete ordered list of tags. Constant array keys fail
even if an earlier stage filters out all input documents.

### Shift values within a partition

Use `$shift` to read another row in the same partition. The stage requires
`sortBy`. A negative `by` looks backward, a positive value looks forward,
and zero reads the current row. Supply an exact integer literal from
−2147483648 through 2147483647. Integral Decimal128 values are accepted.
The offset defines the window, so an explicit `window` is invalid.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { time: 1, _id: 1 },
    output: {
      previous: { $shift: { output: "$temperature", by: -1, default: "unknown" } }
    }
  } }
])
```

The first reading at each station gets `"unknown"`. The same fallback
applies if the previous reading lacks `temperature`. An explicit null
temperature stays null. The default must be a constant expression and
defaults to null when omitted.

Use `default: "$$REMOVE"` to omit `previous` when the shifted row or
temperature is missing. This also removes a preexisting value at the
output path, including a dotted path such as `stats.previous`. To return
the text itself, use `default: { $literal: "$$REMOVE" }`. Runtime variables
such as `$$NOW` can appear in `output` but cause error 9 in `default`.

### Document windows

Use `window: {documents: [-2, "current"]}` to include the current row
and up to two preceding rows. Both ends are inclusive. Supply a
`sortBy` unless both bounds are `"unbounded"`. A reversed pair fails
with error 5339900 and a missing required sort fails with 5339901.

Offsets accept exact signed 32-bit integers, including integral
Decimal128 values and constant expressions such as
`{ $add: [1, 1] }`. Use the keywords `"current"` and `"unbounded"`
directly. A window entirely outside the partition is empty, so
`$sum` returns zero.

Both `documents` and `range` accept command-level `let` variables inside
constant numeric expressions. This example includes the current reading
and up to three preceding readings.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    sortBy: { measuredAt: 1 },
    output: {
      movingTotal: {
        $sum: "$value",
        window: { documents: [{ $subtract: [0, "$$limits.before"] }, "current"] }
      }
    }
  } }
], { let: { limits: { before: 3 } } })
```

The same window stage can run inside a `$facet` branch or a
`$unionWith` or `$lookup` pipeline. Keep `limits` in the aggregate
command's `let` option. If the enclosing `$lookup` also declares
`limits`, the local name hides the command variable. The bound then
fails with error 9 even if the local declaration contains a literal.

A bare variable string such as `"$$lower"` is invalid as a bound.
Use `{ $add: ["$$lower", 0] }` for a signed offset. Document fields,
correlated lookup variables and runtime values such as `$$NOW` cannot
supply constant offsets. These rules also apply to `explain`.

Window `$min` and `$max` ignore missing and null inputs and return null
when no values remain. Ties can affect the BSON type of the result.
For example, if the last two values are Int32 1 and Int64 1, a
`documents: [-1, "current"]` window returns the Int32 for `$min` and
the Int64 for `$max`. Both operators keep the first equal value when
the lower bound is `"unbounded"`. The same rules apply to range windows.

Sliding `$sum` and `$avg` update a running total as rows enter and leave a
document or range window. Each partition starts with a fresh total.
For example, with `documents: [-1, 0]` and inputs `NumberDecimal("1.20")`,
`1`, `2`, `NumberDecimal("1")`, the sums are Decimal128 `1.20`, Decimal128
`2.20`, Int32 `3` and Decimal128 `3.00`. The current inputs determine the
result type, while earlier decimal arithmetic can affect the scale.
NaN and infinities stop affecting the result once they leave the frame.
With no numeric inputs the sum is zero and the average is null.

Sliding `$stdDevPop` and `$stdDevSamp` maintain the sum and squared
deviations per partition. They include entering rows before removing
expired rows, so rounding can differ from recalculating each frame.
For example, with `documents: [-2, 0]` and inputs `1, 2, 3, 3, 3, 3`,
the last two frames both contain three threes. The first returns Int32
zero after a small negative variance is clamped to zero. The next
returns double zero.

Both operators ignore nonnumeric values. A sliding frame containing NaN
or infinity returns null. When those rows expire, FerretDB follows
MongoDB 9.0.9 and resumes using the finite values. MongoDB 8.0.40 can
return a different result after those rows leave. A single finite value
gives Int32 zero for population deviation and null for sample deviation.

Use `["unbounded", "current"]` for a running total. At the extreme
lower offset `-2147483648`, MongoDB 8.0.40 and 9.0.9 discard preceding
rows for sliding accumulators including `$sum`, `$integral`, covariance,
median and percentile calculations. Endpoint operators such as `$first`
and `$derivative` still see the start of the partition. FerretDB follows
this behavior.

### Range windows

Use `window: { range: [lower, upper] }` in `$setWindowFields` to select
rows by their sort value. A range uses a single ascending sort field. Numeric
edges are inclusive offsets from the current sort value, so `[0, 0]` includes
all rows with that value. An edge of `"current"` uses the position of the
current row. Use `"unbounded"` to extend to the edge of the partition.

Numeric ranges accept Decimal128 sort keys and fractional offsets.
For example, `range: [0, NumberDecimal("0.25")]` includes values up to
one quarter above the current value. Both numeric and date ranges accept
constant expressions such as `range: [0, { $add: [1, 1] }]`. Expressions
that depend on a row cannot supply a bound.

Use one ascending sort field. A missing or compound sort returns error
5339902 and a descending sort returns 8947401. A nonnumeric sort value
in a numeric range returns 5429414. With a time unit, the sort value
must be a BSON date or the operation fails with 5429513.

For date values, add a `unit` and use signed 32-bit integer offsets.
Integral Decimal128 values are accepted. If a boundary falls outside
the BSON date range, millisecond offsets return error 159 and larger
units return 5166406.

The following example returns up to three highest readings over the last seven days at
each station.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { recordedAt: 1 },
    output: {
      highest: {
        $maxN: { input: "$value", n: 3 },
        window: { range: [-7, 0], unit: "day" }
      }
    }
  } }
])
```

In a sliding document or range window, `$maxN` selects the latest
ties at the cutoff and returns them newest first. For example, with
case-insensitive English collation and the inputs `"RED"`, `"Red"`,
`"red"` in that order, `n: 2` returns `["red", "Red"]`. With an
unbounded lower limit, the first two ties fill the available slots
and the result is `["Red", "RED"]`. In both cases `$minN` returns
`["RED", "Red"]`.

### Rates and areas in windows

Use `$derivative` for the rate of change between the first and last samples
of an explicit frame. Use `$integral` to sum trapezoids between adjacent
samples. `$integral` uses the full partition when the frame is omitted.
Both operators accept NaN and infinity as readings or numeric sort values.
An integral can return a finite result again after the non-finite segments
leave a sliding frame.

In a document frame, `$derivative` checks the two endpoint sort keys.
`$integral` checks each observation when it enters the frame. For example,
with `documents: ["unbounded", -1]`, the first result is null and neither
operator checks the last row’s sort key. Range frames still need sort
values to locate their boundaries.

Both use one sort field. With
a date sort field, specify a fixed-duration `unit` in the operator
(`millisecond`, `second`, `minute`, `hour`, `day`, or `week`).
A date range frame has its own `unit` for the frame bounds.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { recordedAt: 1 },
    output: {
      changePerHour: {
        $derivative: { input: "$value", unit: "hour" },
        window: { documents: [-1, 0] }
      },
      area: {
        $integral: { input: "$value", unit: "hour" },
        window: { range: [-3, 0], unit: "hour" }
      }
    }
  } }
])
```


### Moving averages and covariance

`$expMovingAvg` smooths readings in the partition's configured sort order.
Specify either a positive integer `N` or an `alpha` strictly between 0 and 1.
The implicit window runs from the beginning of the partition to the current
row. Missing, null, and nonnumeric readings leave the previous result in
place. The result is null until the first numeric reading.

`$covariancePop` and `$covarianceSamp` measure how two expressions vary
together. The input expression should produce a two-element numeric array.
Rows with missing, null, or nonnumeric components are skipped.
Only rows that enter a frame evaluate the pair. For example, with
`documents: [1, 2]`, the first row never contributes, so a division by
zero in its input expression does not raise an error. This matches
MongoDB 8.0.40. MongoDB 9.0.9 raised a division error for the same
excluded first row in both document and range frames.

To calculate sample covariance over the current row and up to four previous rows:

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { recordedAt: 1 },
    output: {
      smoothed: { $expMovingAvg: { input: "$temperature", N: 4 } },
      covariance: {
        $covarianceSamp: ["$temperature", "$humidity"],
        window: { documents: [-4, "current"] }
      }
    }
  } }
])
```


### Top and bottom accumulators

`$top`, `$bottom`, `$topN`, and `$bottomN` rank documents in `$group`,
`$bucket`, `$bucketAuto`, and `$setWindowFields`. Use a non-empty
`sortBy` object to rank candidates and an `output` expression to select
what to return. FerretDB rejects empty sort objects as MongoDB 8.3 does.
MongoDB 8.0 accepts them. Missing output values become null. The `N` forms take a
positive `n` and return an array in ranking order. A group can derive `n` from its
object-valued group key, while a window requires a constant count.

For deterministic ranking, include a unique final key in the accumulator's
`sortBy`, for example `{ score: 1, _id: 1 }`. Otherwise, a sliding window
selects earlier ties for `$top` and `$topN` and later ties for `$bottom`
and `$bottomN`. If rows A, B and C have equal scores in that input order,
a sliding `$bottomN` with `n: 2` returns B and C. A group or window with
an unbounded lower limit keeps A and B. If a fourth row D ranks after
all three, it displaces A and the result becomes B and D in that group
or growing window.

When two sort paths traverse the same array of objects, FerretDB compares
pairs from each element. For example, with `a: [{x: "z", y: "1"},
{x: "á", y: "10"}]`, sorting by `{"a.x": 1, "a.y": 1}` under English
collation at strength 1 selects the pair `("á", "10")`. The value
`"1"` belongs to a different element. With `numericOrdering: true`, a
document containing `{x: "a", y: "2"}` in that array sorts first.
This applies to `find`, `$sort` and ranked accumulators. The returned
documents retain their original strings.

For `$topN` and `$bottomN`, groups optimize `n` before `output` and
windows optimize `output` before `n`. The `sortBy` document stays a
sort specification. An invalid constant group count returns error
7548606 even on empty input. An invalid count derived from a group key
returns 7548607 when that group is processed. FerretDB follows MongoDB
8.0.40 in rejecting a fractional count such as 1.2. MongoDB 9.0.9
accepted that count in the same group queries.

```javascript
db.readings.aggregate([
  { $group: {
    _id: "$station",
    highest: {
      $topN: {
        sortBy: { value: -1, recordedAt: 1, _id: 1 },
        output: { value: "$value", recordedAt: "$recordedAt" },
        n: 3
      }
    }
  } }
])
```

Include a unique sort key when results must be deterministic across equal
scores.


### Top and bottom array expressions

In aggregation and update pipelines, the MongoDB 8.3 expression forms of
`$top`, `$bottom`, `$topN`, and `$bottomN` rank elements of an `input` array.
Use `sortBy: 1` or `sortBy: -1` for whole values, or a compound field sort for
array elements that are documents. For example, an update pipeline can keep
the three highest readings from each document:

```javascript
db.stations.updateMany({}, [
  { $set: { highest: { $topN: { input: "$readings", sortBy: -1, n: 3 } } } }
])
```

The `N` expressions accept a nonnegative integer count and return an array
in the requested sort order. A count of zero yields an empty array for an
array input. A missing or null input yields null.


### Percentiles and medians

Use `$percentile` to return values for a nonempty array of probabilities
from 0 to 1. The results appear in the same order as `p`. Use `$median` to
return just the value at probability 0.5. Both use `method: "approximate"`.

In an expression, `input` can be an array or a single number. In `$group`,
`$bucket`, `$bucketAuto`, and `$setWindowFields`, each document contributes
one numeric observation. Decimal128 inputs and probabilities are converted
to double for the calculation. Percentile and median results are doubles.
Nonnumeric values are ignored. Sliding windows with a bounded lower edge
retain NaN observations during updates and can return NaN. Expressions
and calculations with an unbounded lower edge ignore NaN. If no observations
qualify, the median and each requested percentile are null. Expressions
and sliding windows use nearest ranks. Grouped calculations and windows
with an unbounded lower edge use nearest ranks for small samples and a
bounded t-digest for large ones. Estimates on large samples may differ
slightly from MongoDB's.

For a window such as `documents: ["unbounded", "current"]`, each output
keeps its own digest for the partition. Each row contributes at most once,
so an input containing `$rand` keeps its original value as the frame grows.
With `documents: ["unbounded", -1]`, the first frame is empty and the last
row never enters the digest.

```javascript
db.stations.aggregate([
  { $group: {
    _id: "$region",
    latency: {
      $percentile: {
        input: "$latencyMs",
        p: [0.5, 0.95, 0.99],
        method: "approximate"
      }
    }
  } }
])
```

In `$setWindowFields`, a command-level `let` variable can supply a constant
array of probabilities. This example computes the median and 95th percentile
of latency in seconds over the last 20 readings for each station.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { timestamp: 1 },
    output: {
      latencySeconds: {
        $percentile: {
          input: { $divide: ["$latencyMs", 1000] },
          p: "$$levels",
          method: "approximate"
        },
        window: { documents: [-19, "current"] }
      }
    }
  } }
], { let: { levels: [0.5, 0.95] } })
```

A correlated `$lookup` variable can supply the reading in `input`.
Using it for `p` raises error 7750300 because probabilities must be constant.
The window accumulators `$addToSet`, `$concatArrays`, `$setUnion` and
`$mergeObjects` also accept command and lookup variables in their inputs.

### Distinct values and merged objects

Use `$addToSet` in `$group` or `$setWindowFields` to collect unique values.
The output order is unspecified. A missing field contributes no value.
Explicit null contributes a value, and an array contributes as a single value.

Use `$mergeObjects` as an aggregation expression with one expression that returns an
object or an array of objects, or with a list of object expressions. In `$group` and `$setWindowFields`, provide
one input expression that returns an object for each contributing row.
Null and missing inputs are ignored. Later fields replace earlier fields
with the same name, including embedded documents. An empty frame produces
an empty object.

The window form follows MongoDB 8.3 and requires an unbounded lower bound.
Supply `sortBy` for a bounded upper edge. For example, collect recent authors
and apply settings patches in timestamp order within each account:

```javascript
{
  $setWindowFields: {
    partitionBy: "$accountId",
    sortBy: { timestamp: 1, _id: 1 },
    output: {
      recentAuthors: {
        $addToSet: "$author",
        window: { documents: [-4, "current"] }
      },
      settings: {
        $mergeObjects: "$settingsPatch",
        window: { documents: ["unbounded", "current"] }
      }
    }
  }
}
```

### Concatenated arrays and set unions

In `$group`, `$bucket`, `$bucketAuto`, and `$setWindowFields`, give
`$concatArrays` or `$setUnion` one expression that returns an array
per input document. A missing field contributes no elements. An explicit
null or another non-array value fails the aggregation. Nulls inside an array
are valid elements.

`$concatArrays` keeps duplicates and preserves the order of the input
arrays and their elements. Sort explicitly when that order matters.
`$setUnion` keeps unique elements in an unspecified order. Both operators
keep any nested array as one element.

For example, collect the unique labels across the current event and
the previous four events for each account:

```javascript
{
  $setWindowFields: {
    partitionBy: "$accountId",
    sortBy: { timestamp: 1, _id: 1 },
    output: {
      recentLabels: {
        $setUnion: "$labels",
        window: { documents: [-4, "current"] }
      }
    }
  }
}
```

### Normalize values with `$minMaxScaler`

Use `$minMaxScaler` in `$setWindowFields` to map the smallest and largest
input values in a window to 0 and 1. To choose another output range, supply
both `min` and `max` as constant numeric expressions, with `max` greater
than `min`. If all values in a window are equal, the result is the lower
output bound with its original BSON type. Missing and non-numeric inputs
fail the aggregation. Decimal128 readings and bounds participate in BSON
arithmetic at each step. For decimal precision throughout the calculation,
convert the input to Decimal128 before scaling.

Command `let` variables can supply constant bounds. The input can also use
variables from a correlated `$lookup`. For example, this command maps each
account's scores to a Decimal128 range from 0 to 100.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$accountId",
    output: {
      scaled: { $minMaxScaler: {
        input: { $toDecimal: "$score" }, min: "$$lower", max: "$$upper"
      } }
    }
  } }
], { let: { lower: NumberDecimal("0"), upper: NumberDecimal("100") } })
```

Use the object form with an `input` expression, as accepted by MongoDB 8.3.
A document or range window must include the current row. Without an explicit
window, the scaler uses the whole partition.

```javascript
{
  $setWindowFields: {
    partitionBy: "$accountId",
    sortBy: { timestamp: 1, _id: 1 },
    output: {
      normalizedScore: {
        $minMaxScaler: { input: "$score", min: 0, max: 100 },
        window: { documents: [-19, "current"] }
      }
    }
  }
}
```

### Assign nested fields in an update pipeline

In a `$set` or `$addFields` stage, a nonempty object written directly in
the stage specification sets its nested fields and preserves their siblings.
In the following stage, `profile.previousCity` reads the value of
`profile.city` when the stage starts:

```javascript
{
  $set: {
    profile: { city: "Helsinki", previousCity: "$profile.city" }
  }
}
```

Use `$literal` to replace the entire object. A literal empty object also
clears the field. On SQLite and PostgreSQL, local change streams describe
the nested changes from the resulting before and after images.

### Update array elements with positional paths

The original positional `$` updates one element found by the query. Use
`$elemMatch` when several conditions must match the same element. For example,
`{ scores: { $elemMatch: { $gte: 3, $lte: 6 } } }` matches only if one
score is between 3 and 6. Scalar element predicates can use `$ne`, `$nin`,
or `$not`. For embedded documents, use `$and`, `$or`, or `$nor` to combine
predicates on the element's fields. Separate conjunctive predicates outside
`$elemMatch` can match different elements. A negation by itself
or a predicate that already names an explicit array index supplies no
position for `$`. If the query supplies an index from a different array,
the update applies that index to its target path. A `$set` past the end of
an existing array extends it and fills any intervening positions with null.
Use `$[identifier]` when you need to select target elements independently of
the query's match index.

In modifier updates and `findAndModify`, `$[]` targets every element of
an array and `$[identifier]` targets the elements that match a corresponding
`arrayFilters` document. For example:

```javascript
db.items.updateMany(
  { active: true },
  { $inc: { "scores.$[score]": 1 } },
  { arrayFilters: [{ score: { $gte: 10 } }] }
)
```

For an upsert that inserts a new document, give the array an exact equality
value in the query so there are elements to update. An equality inside
`$and` or an explicit `$eq` alongside other predicates can supply the array.
Repeated and overlapping equality paths are rejected. These paths apply to
modifier updates. Update pipelines use their own array expressions.

Local SQLite and PostgreSQL change streams report the complete array when
several matched elements change. If several elements match and only one
changes, the event contains the complete changed element at its index.
If only one element matches, nested changes retain their individual paths.

### Project the first matching array element

In a find projection, `$elemMatch` keeps only the first matching element
of a top-level array field. It takes its own condition independently of
the find filter. For example, return the first score from 3 through 6:

```javascript
db.items.find({ active: true }, { scores: { $elemMatch: { $gte: 3, $lte: 6 } } })
```

If no element matches, the result omits the field. Matching array fields
appear after ordinary included fields.

Use a positional projection such as `{ "scores.$": 1 }` to use the match
from the query itself. For example, `db.items.find({ scores: { $gte: 3 } },
{ "scores.$": 1 })` returns the score at the matching index. If the query
gets its index from a different array, the projection uses that same index
in `scores`. A missing index or an index outside the projected array
returns an error. Specify at most one positional path in a projection,
and use either positional projection or `$elemMatch` in the same query.
Overlapping paths such as `{ scores: 1, "scores.$": 1 }` are rejected.

### Hash strings and binary data

Use `$hash` to return a BSON binary digest with subtype 0 or `$hexHash` to
return the same digest as uppercase hexadecimal. Both accept UTF-8 strings
or BSON binary payloads. Null or missing input returns null. The algorithm
can be an expression that resolves to `md5`, `sha256`, or `xxh64`.

FerretDB checks option names and expression syntax in BSON field order.
It then folds constant expressions in `input` before `algorithm`, even
when `algorithm` appears first. A constant division by zero in
`algorithm` fails during optimization even with null input. Input type
checks and algorithm selection happen when a document reaches the
expression.

```javascript
db.items.aggregate([
  { $project: { digest: { $hexHash: { input: "$payload", algorithm: "sha256" } } } }
])
```

XXH64 uses seed zero and emits its eight bytes in big-endian order. MD5 is
disabled when Go FIPS mode is enabled. Use SHA-256 when the hash needs
cryptographic properties.

### Generate ObjectIds and inspect binary subtypes

In a pipeline or pipeline update, `{ $createObjectId: {} }` generates a
new BSON ObjectId each time the expression runs. To convert an existing
value, use `$toObjectId`.

Use `$subtype` to inspect a BSON binary field such as a UUID or a vector.
It returns a BSON int32 from 0 to 255. Null, missing and legacy BSON
undefined inputs return null. Other BSON types raise error 10389300.
A constant invalid operand can fail during optimization even if no
documents match. A field reference is evaluated only for matching rows.

```javascript
db.items.aggregate([
  { $set: { generatedId: { $createObjectId: {} }, payloadSubtype: { $subtype: "$payload" } } }
])
```

### Convert between BSON and Extended JSON

`$serializeEJSON` converts BSON to values with Extended JSON type wrappers.
It defaults to relaxed mode, matching MongoDB 8.3.0. Set `relaxed: false`
to wrap finite numeric values with their BSON types. Use `$toString` on
the resulting object or array when you need JSON text.

Both expressions check option names and expression syntax in BSON field
order. Before reading documents, FerretDB folds constant operands in the
order `input`, `relaxed` (serialization only), then `onError`. A constant
division by zero in `onError` therefore fails even if the pipeline matches
no documents. The conversion itself and the boolean check for `relaxed`
run only when a document reaches the expression.

`$deserializeEJSON` recursively restores BSON values from type wrappers
in an input value. If your source is a JSON object or array string, parse
it with `$convert` first. Use `$literal` when you supply a wrapper
directly in a pipeline. Both expressions support MinKey and MaxKey through
`{"$minKey": 1}` and `{"$maxKey": 1}`. These BSON values sort before and
after other BSON types, respectively. Use `$type` with `minKey` or `maxKey`
to match documents that store them. The `{"$symbol": "text"}` wrapper
also preserves deprecated BSON Symbol values. Use `{"$code": "return 1"}`
for BSON Code without a scope document. Add `$scope` with an object value
to represent Code with Scope. Numeric and other typed values inside the
scope follow the selected Extended JSON mode. The `$function` body and the
`$accumulator` function options accept BSON Code or a string. A legacy
DBPointer uses `{"$dbPointer": {"$ref": "db.items", "$id": {"$oid": "010203000000000000000000"}}}`
in both Extended JSON modes.

```javascript
db.items.aggregate([
  { $project: {
    canonical: { $serializeEJSON: { input: "$payload", relaxed: false } },
    count: { $deserializeEJSON: { input: { $literal: { $numberLong: "42" } } } }
  } }
])
```

Both expressions return null for null or missing input and accept an
`onError` expression for conversion failures. The native handler
supports numeric, ObjectId, date, timestamp, binary, UUID, and regex
wrappers along with nested documents and arrays. Wrappers for MinKey,
MaxKey, Undefined, Code, Code with Scope, Symbol, and DBPointer return
a conversion error.
