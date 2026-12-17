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

// Package handlererrors provides handlers errors.
package handlererrors

import (
	"errors"
	"strconv"
	"strings"

	"github.com/FerretDB/wire/wirebson"
)

//go:generate ../../../bin/stringer -linecomment -type ErrorCode

// ErrorCode represents wire protocol error code.
type ErrorCode int32

// WireName returns the MongoDB codeName, including the Location prefix
// for numeric assertion codes without a registered symbolic name.
func (code ErrorCode) WireName() string {
	name := code.String()
	if strings.HasPrefix(name, "ErrorCode(") {
		return "Location" + strconv.FormatInt(int64(code), 10)
	}
	return name
}

const (
	ErrUnsupportedFormat            = ErrorCode(12)  // UnsupportedFormat
	ErrNotExactValueField           = ErrorCode(111) // NotExactValueField
	ErrJSInterpreterFailure         = ErrorCode(139) // JSInterpreterFailure
	ErrDurationOverflow             = ErrorCode(159) // DurationOverflow
	ErrIncompleteTransactionHistory = ErrorCode(217) // IncompleteTransactionHistory
	ErrConversionFailure            = ErrorCode(241) // ConversionFailure
)

// ErrCannotIndexParallelArrays indicates that a compound index would expand independent arrays.
const ErrCannotIndexParallelArrays = ErrorCode(171) // CannotIndexParallelArrays

// ErrOutOfDiskSpace indicates insufficient storage capacity.
const ErrOutOfDiskSpace = ErrorCode(14031) // OutOfDiskSpace

// ErrHashedIndexArray indicates that an indexed path reaches an array.
const ErrHashedIndexArray = ErrorCode(16766) // Location16766

const (
	ErrRoleNotFound                       = ErrorCode(31)  // RoleNotFound
	ErrNoSuchKey                          = ErrorCode(4)   // NoSuchKey
	ErrWriteConcernFailed                 = ErrorCode(64)  // WriteConcernFailed
	ErrUnknownReplWriteConcern            = ErrorCode(79)  // UnknownReplWriteConcern
	ErrUnsatisfiableWriteConcern          = ErrorCode(100) // UnsatisfiableWriteConcern
	ErrWriteConflict                      = ErrorCode(112) // WriteConflict
	ErrHostUnreachable                    = ErrorCode(6)   // HostUnreachable
	ErrTransactionCommitted               = ErrorCode(256) // TransactionCommitted
	ErrNoSuchTransaction                  = ErrorCode(251) // NoSuchTransaction
	ErrOperationNotSupportedInTransaction = ErrorCode(263) // OperationNotSupportedInTransaction
	ErrTransactionTooOld                  = ErrorCode(225) // TransactionTooOld

	errUnset = ErrorCode(0) // Unset

	// For ProtocolError only.
	errInternalError = ErrorCode(1) // InternalError

	// ErrResumeTokenDataType indicates that a resume token lacks string data.
	ErrResumeTokenDataType = ErrorCode(40647) // Location40647

	// ErrResumeTokenEmpty indicates that a resume token has empty data.
	ErrResumeTokenEmpty = ErrorCode(40649) // Location40649

	// ErrNoMatchingDocument indicates that a required change stream image is unavailable.
	ErrNoMatchingDocument = ErrorCode(47) // NoMatchingDocument

	// ErrInvalidResumeToken indicates a token that cannot be used to resume a change stream.
	ErrInvalidResumeToken = ErrorCode(260) // InvalidResumeToken

	// ErrChangeStreamFatal indicates a non-resumable change stream failure.
	ErrChangeStreamFatal = ErrorCode(280) // ChangeStreamFatalError

	// ErrChangeStreamHistoryLost indicates that a resume position is no longer available.
	ErrChangeStreamHistoryLost = ErrorCode(286) // ChangeStreamHistoryLost

	// ErrExceededMemoryLimit indicates an expression exceeds its memory budget.
	ErrExceededMemoryLimit = ErrorCode(146) // ExceededMemoryLimit

	// ErrNoQueryExecutionPlans indicates that no query plan satisfies the request.
	ErrNoQueryExecutionPlans = ErrorCode(291) // NoQueryExecutionPlans

	// ErrQueryExceededMemoryLimitNoDiskUseAllowed indicates a command may not spill to disk.
	ErrQueryExceededMemoryLimitNoDiskUseAllowed = ErrorCode(292) // QueryExceededMemoryLimitNoDiskUseAllowed

	// ErrBSONObjectTooLarge indicates that a BSON result cannot fit in a response.
	ErrBSONObjectTooLarge = ErrorCode(10334) // BSONObjectTooLarge

	// ErrBadValue indicates wrong input.
	ErrBadValue = ErrorCode(2) // BadValue

	// ErrFailedToParse indicates user input parsing failure.
	ErrFailedToParse = ErrorCode(9) // FailedToParse

	// ErrUserNotFound indicates an user was not found for the accessed database.
	ErrUserNotFound = ErrorCode(11) // UserNotFound

	// ErrUnauthorized indicates that cursor is not authorized to access another namespace.
	ErrUnauthorized = ErrorCode(13) // Unauthorized

	// ErrTypeMismatch for $sort indicates that the expression in the $sort is not an object.
	ErrTypeMismatch = ErrorCode(14) // TypeMismatch

	// ErrOverflow indicates that a value exceeds a supported limit.
	ErrOverflow = ErrorCode(15) // Overflow

	// ErrInvalidLength indicates an invalid write batch length.
	ErrInvalidLength = ErrorCode(16) // InvalidLength

	// ErrProtocolError indicates SASL handshake failed.
	ErrProtocolError = ErrorCode(17) // ProtocolError

	// ErrAuthenticationFailed indicates failed authentication.
	ErrAuthenticationFailed = ErrorCode(18) // AuthenticationFailed

	// ErrIllegalOperation indicated that operation is illegal.
	ErrIllegalOperation = ErrorCode(20) // IllegalOperation

	// ErrNamespaceNotFound indicates that a collection is not found.
	ErrNamespaceNotFound = ErrorCode(26) // NamespaceNotFound

	// ErrIndexNotFound indicates that a index is not found for the given name.
	ErrIndexNotFound = ErrorCode(27) // IndexNotFound

	// ErrUnsuitableValueType indicates that field could not be created for given value.
	ErrUnsuitableValueType = ErrorCode(28) // PathNotViable

	// ErrConflictingUpdateOperators indicates that $set, $inc or $setOnInsert were used together.
	ErrConflictingUpdateOperators = ErrorCode(40) // ConflictingUpdateOperators

	// ErrCursorNotFound indicates that cursor is not found.
	ErrCursorNotFound = ErrorCode(43) // CursorNotFound

	// ErrNamespaceExists indicates that the collection already exists.
	ErrNamespaceExists = ErrorCode(48) // NamespaceExists

	// ErrMaxTimeMSExpired indicates the MaxTimeMS expired.
	ErrMaxTimeMSExpired = ErrorCode(50) // MaxTimeMSExpired

	// ErrDollarPrefixedFieldName indicates the field name is prefixed with $.
	ErrDollarPrefixedFieldName = ErrorCode(52) // DollarPrefixedFieldName

	// ErrInvalidID indicates that _id field is invalid.
	ErrInvalidID = ErrorCode(53) // InvalidIdField

	// ErrNotSingleValueField indicates conflicting equalities in an upsert query.
	ErrNotSingleValueField = ErrorCode(54) // NotSingleValueField

	// ErrEmptyName indicates that the field name is empty.
	ErrEmptyName = ErrorCode(56) // EmptyFieldName

	// ErrCommandNotFound indicates unknown command input.
	ErrCommandNotFound = ErrorCode(59) // CommandNotFound

	// ErrImmutableField indicates that _id field is immutable.
	ErrImmutableField = ErrorCode(66) // ImmutableField

	// ErrCommandNotSupportedOnView indicates an operation requires a collection.
	ErrCommandNotSupportedOnView = ErrorCode(166) // CommandNotSupportedOnView

	// ErrCannotCreateIndex indicates that index creation process failed because some data are not valid.
	ErrCannotCreateIndex = ErrorCode(67) // CannotCreateIndex

	// ErrIndexAlreadyExists indicates that identical index already exists.
	ErrIndexAlreadyExists = ErrorCode(68) // IndexAlreadyExists

	// ErrInvalidOptions indicates that invalid options were passed.
	ErrInvalidOptions = ErrorCode(72) // InvalidOptions

	// ErrInvalidNamespace indicates that the collection name is invalid.
	ErrInvalidNamespace = ErrorCode(73) // InvalidNamespace

	// ErrIndexOptionsConflict indicates that index build process failed due to options conflict.
	ErrIndexOptionsConflict = ErrorCode(85) // IndexOptionsConflict

	// ErrIndexKeySpecsConflict indicates that index build process failed due to key specs conflict.
	ErrIndexKeySpecsConflict = ErrorCode(86) // IndexKeySpecsConflict

	// ErrOperationFailed indicates that the operation failed.
	ErrOperationFailed = ErrorCode(96) // OperationFailed

	// ErrDocumentValidationFailure indicates that document validation failed.
	ErrDocumentValidationFailure = ErrorCode(121) // DocumentValidationFailure

	// ErrIncompatibleCollationVersion indicates the requested collation version is unavailable.
	ErrIncompatibleCollationVersion = ErrorCode(161) // IncompatibleCollationVersion

	// ErrInvalidIndexSpecificationOption indicates that the index option is invalid.
	ErrInvalidIndexSpecificationOption = ErrorCode(197) // InvalidIndexSpecificationOption

	// ErrInvalidPipelineOperator indicates that provided aggregation operator is invalid.
	ErrInvalidPipelineOperator = ErrorCode(168) // InvalidPipelineOperator

	// ErrClientMetadataCannotBeMutated indicates that client metadata cannot be mutated.
	ErrClientMetadataCannotBeMutated = ErrorCode(186) // ClientMetadataCannotBeMutated

	// ErrNotImplemented indicates that a flag or command is not implemented.
	ErrNotImplemented = ErrorCode(238) // NotImplemented

	// ErrMechanismUnavailable indicates that the authentication mechanism is unavailable.
	ErrMechanismUnavailable = ErrorCode(334) // MechanismUnavailable

	// ErrUnsupportedOpQueryCommand indicates that given op query is not supported.
	ErrUnsupportedOpQueryCommand = ErrorCode(352) // UnsupportedOpQueryCommand

	// ErrIndexesWrongType indicates that indexes parameter has wrong type.
	ErrIndexesWrongType = ErrorCode(10065) // Location10065

	// ErrDuplicateKeyInsert indicates duplicate key violation on inserting document.
	ErrDuplicateKeyInsert = ErrorCode(11000) // DuplicateKey

	// ErrOutSystemCollection indicates a system collection was selected for $out.
	ErrOutSystemCollection = ErrorCode(17385) // Location17385

	// ErrMergeSystemCollection indicates a system collection was selected for $merge.
	ErrMergeSystemCollection = ErrorCode(31319) // Location31319

	// ErrMergeDuplicateKey indicates a merge key is repeated.
	ErrMergeDuplicateKey = ErrorCode(31465) // Location31465

	// ErrMergeKeyType indicates a merge key is not a string.
	ErrMergeKeyType = ErrorCode(51134) // Location51134

	// ErrMergeIntoType indicates the merge destination is neither string nor object.
	ErrMergeIntoType = ErrorCode(51178) // Location51178

	// ErrMergeModeCombination indicates the two merge modes are incompatible.
	ErrMergeModeCombination = ErrorCode(51181) // Location51181

	// ErrMergeUniqueIndexRequired indicates that no destination index supports the merge keys.
	ErrMergeUniqueIndexRequired = ErrorCode(51183) // Location51183

	// ErrMergeKeysType indicates the merge keys are neither string nor array.
	ErrMergeKeysType = ErrorCode(51186) // Location51186

	// ErrMergeKeysEmpty indicates the merge key array is empty.
	ErrMergeKeysEmpty = ErrorCode(51187) // Location51187

	// ErrMergeWhenMatchedType indicates whenMatched is neither a string nor a pipeline.
	ErrMergeWhenMatchedType = ErrorCode(51191) // Location51191

	// ErrMergeLetMode indicates let is used outside a matched merge pipeline.
	ErrMergeLetMode = ErrorCode(51199) // Location51199

	// ErrMergeReservedNew indicates the reserved new variable was given an invalid value.
	ErrMergeReservedNew = ErrorCode(51273) // Location51273

	// ErrMergeMissingCollection indicates the merge destination has no collection.
	ErrMergeMissingCollection = ErrorCode(5786801) // Location5786801

	// ErrOutTargetType indicates that an $out argument is neither a string nor a document.
	ErrOutTargetType = ErrorCode(16990) // Location16990

	// ErrStageMustBeLast indicates that a terminal aggregation stage is out of position.
	ErrStageMustBeLast = ErrorCode(40601) // Location40601

	// ErrSetBadExpression indicates set expression is not object.
	ErrSetBadExpression = ErrorCode(40272) // Location40272

	// ErrStageGroupInvalidFields indicates group's fields must be an object.
	ErrStageGroupInvalidFields = ErrorCode(15947) // Location15947

	// ErrStageGroupID indicates _id for a group can only be specified once.
	ErrStageGroupID = ErrorCode(15948) // Location15948

	// ErrStageGroupMissingID indicates that group is missing an _id.
	ErrStageGroupMissingID = ErrorCode(15955) // Location15955

	// ErrStageLimitZero indicated that limit field is not positive.
	ErrStageLimitZero = ErrorCode(15958) // Location15958

	// ErrMatchBadExpression indicates match filter is not object.
	ErrMatchBadExpression = ErrorCode(15959) // Location15959

	// ErrProjectBadExpression indicates projection value wrong type.
	ErrProjectBadExpression = ErrorCode(15969) // Location15969

	// ErrSortBadExpression indicates sort expression is not object.
	ErrSortBadExpression = ErrorCode(15973) // Location15973

	// ErrSortUnsupportedExpression indicates that a sort expression is not $meta.
	ErrSortUnsupportedExpression = ErrorCode(17312) // Location17312

	// ErrSortInvalidMetadata indicates that metadata is unavailable as a sort key.
	ErrSortInvalidMetadata = ErrorCode(31138) // Location31138

	// ErrSortDuplicatePath indicates a repeated sort path.
	ErrSortDuplicatePath = ErrorCode(7472500) // Location7472500

	// Array ranking expression parser and runtime errors.
	ErrArrayTopSpecType          = ErrorCode(7212113) // Location7212113
	ErrArrayTopUnknownOption     = ErrorCode(7212114) // Location7212114
	ErrArrayTopMissingInput      = ErrorCode(7212115) // Location7212115
	ErrArrayTopInputType         = ErrorCode(721213)  // Location721213
	ErrArrayBottomSpecType       = ErrorCode(7212122) // Location7212122
	ErrArrayBottomUnknownOption  = ErrorCode(7212123) // Location7212123
	ErrArrayBottomMissingInput   = ErrorCode(7212124) // Location7212124
	ErrArrayBottomInputType      = ErrorCode(721217)  // Location721217
	ErrArrayTopNSpecType         = ErrorCode(721218)  // Location721218
	ErrArrayTopNUnknownOption    = ErrorCode(721219)  // Location721219
	ErrArrayTopNMissingInput     = ErrorCode(7212111) // Location7212111
	ErrArrayTopNMissingCount     = ErrorCode(7212110) // Location7212110
	ErrArrayTopNInputType        = ErrorCode(721211)  // Location721211
	ErrArrayTopNCountType        = ErrorCode(721210)  // Location721210
	ErrArrayTopNNegativeCount    = ErrorCode(721212)  // Location721212
	ErrArrayBottomNSpecType      = ErrorCode(7212117) // Location7212117
	ErrArrayBottomNUnknownOption = ErrorCode(7212118) // Location7212118
	ErrArrayBottomNMissingInput  = ErrorCode(7212120) // Location7212120
	ErrArrayBottomNMissingCount  = ErrorCode(7212119) // Location7212119
	ErrArrayBottomNInputType     = ErrorCode(721215)  // Location721215
	ErrArrayBottomNCountType     = ErrorCode(721214)  // Location721214
	ErrArrayBottomNNegativeCount = ErrorCode(721216)  // Location721216

	// ErrSortArraySpecType indicates a non-object specification in $sortArray.
	ErrSortArraySpecType = ErrorCode(2942500) // Location2942500

	// ErrSortArrayUnknownOption indicates an unrecognized option in $sortArray.
	ErrSortArrayUnknownOption = ErrorCode(2942501) // Location2942501

	// ErrSortArrayMissingInput indicates a missing input operand in $sortArray.
	ErrSortArrayMissingInput = ErrorCode(2942502) // Location2942502

	// ErrSortArrayMissingSortBy indicates a missing sort pattern in $sortArray.
	ErrSortArrayMissingSortBy = ErrorCode(2942503) // Location2942503

	// ErrSortArrayInputType indicates a non-array input value in $sortArray.
	ErrSortArrayInputType = ErrorCode(2942504) // Location2942504

	// ErrSortArrayInvalidPattern indicates an invalid field sort pattern in $sortArray.
	ErrSortArrayInvalidPattern = ErrorCode(2942505) // Location2942505

	// ErrSortArrayDirection indicates an invalid whole-element direction in $sortArray.
	ErrSortArrayDirection = ErrorCode(2942506) // Location2942506

	// ErrSortArrayPatternType indicates an unsupported sort pattern type in $sortArray.
	ErrSortArrayPatternType = ErrorCode(2942507) // Location2942507

	// ErrRankSelectionEmptySort indicates an empty sortBy in a top or bottom accumulator.
	ErrRankSelectionEmptySort = ErrorCode(9657900) // Location9657900

	// ErrSortBadValue indicates bad value in sort input.
	ErrSortBadValue = ErrorCode(15974) // Location15974

	// ErrSortBadOrder indicates bad sort order input.
	ErrSortBadOrder = ErrorCode(15975) // Location15975

	// ErrSortMissingKey indicates sort stage is missing sort key.
	ErrSortMissingKey = ErrorCode(15976) // Location15976

	// ErrGroupDuplicateFieldName indicates that duplicate field name is specified.
	ErrGroupDuplicateFieldName = ErrorCode(16406) // Location16406

	// ErrStageUnwindWrongType indicates $unwind stage argument has unexpected type.
	ErrStageUnwindWrongType = ErrorCode(15981) // Location15981

	// ErrExpressionWrongLenOfFields indicates that aggregation expression has too much fields.
	ErrExpressionWrongLenOfFields = ErrorCode(15983) // Location15983

	// ErrPathContainsEmptyElement indicates that the path contains an empty element.
	ErrPathContainsEmptyElement = ErrorCode(15998) // Location15998

	// ErrOperatorWrongLenOfArgs indicates that aggregation operator contains
	// wrong amount of arguments.
	ErrOperatorWrongLenOfArgs = ErrorCode(16020) // Location16020

	// ErrFieldPathInvalidName indicates that FieldPath is invalid.
	ErrFieldPathInvalidName = ErrorCode(16410) // Location16410

	// ErrFieldPathEmbeddedNull indicates that a field path contains a null byte.
	ErrFieldPathEmbeddedNull = ErrorCode(16411) // Location16411

	// ErrGroupInvalidFieldPath indicates invalid path is given for group _id.
	ErrGroupInvalidFieldPath = ErrorCode(16872) // Location16872

	// ErrBadNumberToReturn indicates that invalid number to return was given for op query.
	ErrBadNumberToReturn = ErrorCode(16979) // Location16979

	// ErrCannotExtractGeoKeys indicates an invalid geometry in a geospatial index.
	ErrCannotExtractGeoKeys = ErrorCode(16755) // Location16755

	// ErrGroupUndefinedVariable indicates the variable is not defined.
	ErrGroupUndefinedVariable = ErrorCode(17276) // Location17276

	// ErrInvalidArg indicates invalid argument in projection document.
	ErrInvalidArg = ErrorCode(28667) // Location28667

	// ErrSliceFirstArg for $slice indicates that the first argument is not an array.
	ErrSliceFirstArg = ErrorCode(28724) // Location28724

	// ErrStageUnsetNoPath indicates that $unwind aggregation stage is empty.
	ErrStageUnsetNoPath = ErrorCode(31119) // Location31119

	// ErrStageUnsetArrElementInvalidType indicates that $unset stage arguments has array with unexpected type.
	ErrStageUnsetArrElementInvalidType = ErrorCode(31120) // Location31120

	// ErrStageUnsetInvalidType indicates that $unset stage arguments has unexpected type.
	ErrStageUnsetInvalidType = ErrorCode(31002) // Location31002

	// ErrStageUnwindNoPath indicates that $unwind aggregation stage is empty.
	ErrStageUnwindNoPath = ErrorCode(28812) // Location28812

	// ErrStageUnwindNoPrefix indicates that $unwind aggregation stage doesn't include '$' prefix.
	ErrStageUnwindNoPrefix = ErrorCode(28818) // Location28818

	// ErrUnsetPathCollision indicates that an $unset path creates collision at another path in arguments.
	ErrUnsetPathCollision = ErrorCode(31249) // Location31249

	// ErrUnsetPathOverwrite indicates that an $unset path have overwrites another path in arguments.
	ErrUnsetPathOverwrite = ErrorCode(31250) // Location31250

	// ErrProjectExpressionInExclusion indicates an expression other than $meta in an exclusion projection.
	ErrProjectExpressionInExclusion = ErrorCode(31252) // Location31252

	// ErrProjectLiteralInExclusion indicates a literal or field reference in an exclusion projection.
	ErrProjectLiteralInExclusion = ErrorCode(31310) // Location31310

	// ErrProjectionInEx for $elemMatch indicates that inclusion statement found
	// while projection document already marked as exclusion.
	ErrProjectionInEx = ErrorCode(31253) // Location31253

	// ErrProjectionExIn for $elemMatch indicates that exclusion statement found
	// while projection document already marked as inclusion.
	ErrProjectionExIn = ErrorCode(31254) // Location31254

	// ErrElemMatchAfterPositional indicates an $elemMatch projection after a positional projection.
	ErrElemMatchAfterPositional = ErrorCode(31255) // Location31255

	// ErrPositionalAfterElemMatch indicates a positional projection after an $elemMatch projection.
	ErrPositionalAfterElemMatch = ErrorCode(31256) // Location31256

	// ErrPositionalProjectionExpression indicates an expression on a positional projection path.
	ErrPositionalProjectionExpression = ErrorCode(31271) // Location31271

	// ErrElemMatchProjectionArgument indicates a non-document $elemMatch projection argument.
	ErrElemMatchProjectionArgument = ErrorCode(31274) // Location31274
	// ErrNestedElemMatchProjection indicates a dotted $elemMatch projection path.
	ErrNestedElemMatchProjection = ErrorCode(31275) // Location31275

	// ErrMultiplePositionalProjections indicates multiple positional projection paths.
	ErrMultiplePositionalProjections = ErrorCode(31276) // Location31276

	// ErrAggregatePositionalProject indicates that positional projection cannot be used in aggregation.
	ErrAggregatePositionalProject = ErrorCode(31324) // Location31324

	// ErrAggregateInvalidExpression indicates that projection expression does not exist.
	ErrAggregateInvalidExpression = ErrorCode(31325) // Location31325

	// ErrWrongPositionalOperatorLocation indicates that there can only be one positional
	// operator at the end.
	ErrWrongPositionalOperatorLocation = ErrorCode(31394) // Location31394

	// ErrExclusionPositionalProjection indicates that exclusion cannot use positional projection.
	ErrExclusionPositionalProjection = ErrorCode(31395) // Location31395

	// ErrIndexOfArrayRequiresArray indicates an invalid input to $indexOfArray.
	ErrIndexOfArrayRequiresArray = ErrorCode(40090) // Location40090

	// ErrIndexOfArrayIntegralBound indicates a bound that is not an integral int32 value.
	ErrIndexOfArrayIntegralBound = ErrorCode(40096) // Location40096

	// ErrIndexOfArrayNegativeBound indicates an integral bound less than zero.
	ErrIndexOfArrayNegativeBound = ErrorCode(40097) // Location40097

	// ErrIndexOfArrayConstantInput indicates a known non-array input during optimization.
	ErrIndexOfArrayConstantInput = ErrorCode(50809) // Location50809

	// ErrStageCountNonString indicates that $count aggregation stage expected string.
	ErrStageCountNonString = ErrorCode(40156) // Location40156

	// ErrStageCountNonEmptyString indicates that $count aggregation stage expected non-empty string.
	ErrStageCountNonEmptyString = ErrorCode(40157) // Location40157

	// ErrStageCountBadPrefix indicates that $count stage cannot have invalid prefix.
	ErrStageCountBadPrefix = ErrorCode(40158) // Location40158

	// ErrStageCountBadValue indicates that $count stage contains invalid value.
	ErrStageCountBadValue = ErrorCode(40160) // Location40160

	// ErrAddFieldsPathConflict indicates overlapping output paths in an assignment stage.
	ErrAddFieldsPathConflict = ErrorCode(40176) // Location40176

	// ErrAddFieldsExpressionWrongAmountOfArgs indicates that $addFields stage expression contain invalid
	// amount of arguments.
	ErrAddFieldsExpressionWrongAmountOfArgs = ErrorCode(40181) // Location40181

	// ErrAddFieldsDottedSubfield indicates a dotted name in a nested assignment specification.
	ErrAddFieldsDottedSubfield = ErrorCode(40183) // Location40183

	// ErrStageGroupUnaryOperator indicates that $sum is a unary operator.
	ErrStageGroupUnaryOperator = ErrorCode(40237) // Location40237

	// ErrStageGroupMultipleAccumulator indicates that group field must specify one accumulator.
	ErrStageGroupMultipleAccumulator = ErrorCode(40238) // Location40238

	// ErrUnrecognizedPipelineStage indicates an unknown aggregation stage name.
	ErrUnrecognizedPipelineStage = ErrorCode(40324) // Location40324

	// ErrStageGroupInvalidAccumulator indicates invalid accumulator field.
	ErrStageGroupInvalidAccumulator = ErrorCode(40234) // Location40234

	// ErrStageInvalid indicates invalid aggregation pipeline stage.
	ErrStageInvalid = ErrorCode(40323) // Location40323

	// ErrEmptyFieldPath indicates that the field path is empty.
	ErrEmptyFieldPath = ErrorCode(40352) // Location40352

	// ErrInvalidFieldPath indicates that the field path is not valid.
	ErrInvalidFieldPath = ErrorCode(40353) // Location40353

	// ErrMissingField indicates that the required field in document is missing.
	ErrMissingField = ErrorCode(40414) // Location40414

	// ErrFailedToParseInput indicates invalid input (absent or malformed fields).
	ErrFailedToParseInput = ErrorCode(40415) // Location40415

	// ErrCollStatsIsNotFirstStage indicates that $collStats must be the first stage in the pipeline.
	ErrCollStatsIsNotFirstStage = ErrorCode(40602) // Location40602

	// ErrOpQueryInvalidField indicates that the field is not allowed for op query.
	ErrOpQueryInvalidField = ErrorCode(40621) // Location40621

	// ErrSetEmptyPassword indicates that a password must not be empty.
	ErrSetEmptyPassword = ErrorCode(50687) // Location50687

	// ErrStringProhibited indicates that a password contains prohibited runes.
	ErrStringProhibited = ErrorCode(50692) // Location50692

	// ErrFreeMonitoringDisabled indicates that free monitoring is disabled
	// by command-line or config file.
	ErrFreeMonitoringDisabled = ErrorCode(50840) // Location50840

	// ErrUserAlreadyExists indicates that user already exists.
	ErrUserAlreadyExists = ErrorCode(51003) // Location51003

	// ErrValueNegative indicates that value must not be negative.
	ErrValueNegative = ErrorCode(51024) // Location51024

	// ErrRegexOptions indicates regex options error.
	ErrRegexOptions = ErrorCode(51075) // Location51075

	// ErrRegexMissingParen indicates missing parentheses in regex expression.
	ErrRegexMissingParen = ErrorCode(51091) // Location51091

	// ErrBadRegexOption indicates bad regex option value passed.
	ErrBadRegexOption = ErrorCode(51108) // Location51108

	// ErrBadPositionalProjection indicates that positional operator could not find a matching element in the array.
	ErrBadPositionalProjection = ErrorCode(51246) // Location51246

	// ErrElementMismatchPositionalProjection indicates that unexpected element was present at projection path.
	ErrElementMismatchPositionalProjection = ErrorCode(51247) // Location51247

	// ErrZipSpecType indicates the option specification is not a document.
	ErrZipSpecType = ErrorCode(34460) // Location34460

	// ErrZipInputsType indicates inputs is not an array.
	ErrZipInputsType = ErrorCode(34461) // Location34461

	// ErrZipDefaultsType indicates defaults is not an array.
	ErrZipDefaultsType = ErrorCode(34462) // Location34462

	// ErrZipLongestType indicates useLongestLength is not a boolean.
	ErrZipLongestType = ErrorCode(34463) // Location34463

	// ErrZipUnknownOption indicates an unknown option was supplied.
	ErrZipUnknownOption = ErrorCode(34464) // Location34464

	// ErrZipNoInputs indicates there are no input expressions.
	ErrZipNoInputs = ErrorCode(34465) // Location34465

	// ErrZipPaddingRequired indicates defaults were supplied without padding.
	ErrZipPaddingRequired = ErrorCode(34466) // Location34466

	// ErrZipDefaultCount indicates defaults and inputs have different lengths.
	ErrZipDefaultCount = ErrorCode(34467) // Location34467

	// ErrZipInputType indicates an input expression returned a non-array value.
	ErrZipInputType = ErrorCode(34468) // Location34468

	// ErrEmptySubProject indicates that subprojection mustn't be empty.
	ErrEmptySubProject = ErrorCode(51270) // Location51270

	// ErrEmptyProject indicates that projection specification must have at least one field.
	ErrEmptyProject = ErrorCode(51272) // Location51272

	// ErrGetFieldUnknownOption indicates an unknown option was specified.
	ErrGetFieldUnknownOption = ErrorCode(3041701) // Location3041701

	// ErrGetFieldMissingField indicates the field expression is required.
	ErrGetFieldMissingField = ErrorCode(3041702) // Location3041702

	// ErrGetFieldMissingInput indicates the input expression is required.
	ErrGetFieldMissingInput = ErrorCode(3041703) // Location3041703

	// ErrGetFieldNameType indicates the field expression did not produce a string.
	ErrGetFieldNameType = ErrorCode(3041704) // Location3041704

	// ErrSetFieldSpecType indicates the specification is not a document.
	ErrSetFieldSpecType = ErrorCode(4161100) // Location4161100

	// ErrSetFieldUnknownOption indicates an option is unknown.
	ErrSetFieldUnknownOption = ErrorCode(4161101) // Location4161101

	// ErrSetFieldMissingField indicates field is required.
	ErrSetFieldMissingField = ErrorCode(4161102) // Location4161102

	// ErrSetFieldMissingValue indicates value is required.
	ErrSetFieldMissingValue = ErrorCode(4161103) // Location4161103

	// ErrSetFieldInputType indicates input did not produce an object.
	ErrSetFieldInputType = ErrorCode(4161105) // Location4161105

	// ErrSetFieldNonConstant indicates the field expression is not constant.
	ErrSetFieldNonConstant = ErrorCode(4161106) // Location4161106

	// ErrSetFieldNameType indicates the field name is not a string.
	ErrSetFieldNameType = ErrorCode(4161107) // Location4161107

	// ErrSetFieldFieldPath indicates a field path was used as the name.
	ErrSetFieldFieldPath = ErrorCode(4161108) // Location4161108

	// ErrSetFieldMissingInput indicates input is required.
	ErrSetFieldMissingInput = ErrorCode(4161109) // Location4161109

	// ErrDuplicateField indicates duplicate field is specified.
	ErrDuplicateField = ErrorCode(4822819) // Location4822819

	// ErrStageSkipBadValue indicates that $skip stage contains invalid value.
	ErrStageSkipBadValue = ErrorCode(5107200) // Location5107200

	// ErrStageLimitInvalidArg indicates invalid argument for the aggregation $limit stage.
	ErrStageLimitInvalidArg = ErrorCode(5107201) // Location5107201

	// ErrStageCollStatsInvalidArg indicates invalid argument for the aggregation $collStats stage.
	ErrStageCollStatsInvalidArg = ErrorCode(5447000) // Location5447000

	// ErrOpQueryCollectionSuffixMissing indicates that op query collection does not contain .$cmd suffix.
	ErrOpQueryCollectionSuffixMissing = ErrorCode(5739101) // Location5739101

	// ErrChangeStreamSplitSpec indicates that the split stage argument is not an empty document.
	ErrChangeStreamSplitSpec = ErrorCode(7182800) // Location7182800

	// ErrChangeStreamSplitPosition indicates that the split stage is not last.
	ErrChangeStreamSplitPosition = ErrorCode(7182802) // Location7182802

	// ErrStageIndexedStringVectorDuplicate indicates that input to IndexedStringVector contained duplicate values.
	ErrStageIndexedStringVectorDuplicate = ErrorCode(7582300) // Location7582300
)

// ErrInfo represents additional optional error information.
type ErrInfo struct {
	Argument string // command's argument, operator, or aggregation pipeline stage that caused an error
}

// ProtoErr represents protocol error type.
type ProtoErr interface {
	// Error returns error representation for logging and debugging.
	error

	// Document returns error representation for returning to the client.
	Document() *wirebson.Document

	// Info returns additional error information, or nil.
	Info() *ErrInfo
}

// ProtocolError converts any error to wire protocol error.
//
// Nil panics (it never should be passed),
// [*CommandError] or [*WriteErrors] (possibly wrapped) are returned unwrapped,
// any other values (including lazy errors) are returned as CommandError with InternalError code.
func ProtocolError(err error) ProtoErr {
	if err == nil {
		panic("err is nil")
	}

	var commandErr *CommandError
	if errors.As(err, &commandErr) {
		return commandErr
	}

	var writeErr *WriteErrors
	if errors.As(err, &writeErr) {
		return writeErr
	}

	//nolint:errorlint // only *CommandError could be returned
	return NewCommandError(errInternalError, err).(*CommandError)
}
