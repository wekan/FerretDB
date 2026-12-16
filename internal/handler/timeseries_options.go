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

package handler

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// parseTimeSeriesOptions validates and normalizes time-series creation options.
func parseTimeSeriesOptions(command string, value any) (backends.TimeSeriesOptions, error) {
	opts, presence, err := decodeTimeSeriesOptions(command, value)
	if err != nil {
		return opts, err
	}
	hasGranularity, hasSpan, hasRounding := presence.granularity, presence.span, presence.rounding

	switch {
	case strings.Contains(opts.TimeField, "."):
		return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, "'timeField' must be a top-level field and not contain a '.'")
	case strings.Contains(opts.MetaField, "."):
		return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, "'metaField' must be a top-level field and not contain a '.'")
	case opts.HasMetaField && opts.MetaField == opts.TimeField:
		return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, "'metaField' cannot be the same as 'timeField'")
	case opts.MetaField == "_id":
		return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, "'metaField' cannot be \"_id\"")
	}

	if !hasGranularity && (hasSpan || hasRounding) {
		if !hasSpan || !hasRounding || opts.BucketMaxSpanSeconds != opts.BucketRoundingSeconds {
			return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, "Time-series 'bucketRoundingSeconds' must be equal to 'bucketMaxSpanSeconds'")
		}
		return opts, nil
	}

	if !hasGranularity {
		opts.Granularity = "seconds"
	}

	span, err := timeSeriesGranularitySpan(command, opts.Granularity)
	if err != nil {
		return opts, err
	}

	if hasSpan && opts.BucketMaxSpanSeconds != span {
		msg := fmt.Sprintf("Time-series 'bucketMaxSpanSeconds' cannot be set to a value other than the default of %d for the provided granularity", span)
		return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, msg)
	}
	if hasRounding {
		return opts, timeSeriesError(command, handlererrors.ErrInvalidOptions, "Time-series 'bucketRoundingSeconds' cannot be set alongside the granularity parameter")
	}

	opts.BucketMaxSpanSeconds = span
	return opts, nil
}

func parseTimeSeriesBucketingChange(value any) (backends.TimeSeriesOptions, error) {
	opts, presence, err := decodeTimeSeriesOptions("collMod", value)
	if err != nil {
		return opts, err
	}
	if presence.granularity {
		if presence.span || presence.rounding {
			return opts, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidOptions,
				"Cannot combine granularity with custom time-series bucket intervals", "collMod")
		}
		opts.BucketMaxSpanSeconds, err = timeSeriesGranularitySpan("collMod", opts.Granularity)
		return opts, err
	}
	if presence.span != presence.rounding {
		return opts, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidOptions,
			"Timeseries 'bucketMaxSpanSeconds' and 'bucketRoundingSeconds' need to be set alongside each other", "collMod")
	}
	if opts.BucketMaxSpanSeconds != opts.BucketRoundingSeconds {
		return opts, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidOptions,
			"Timeseries 'bucketRoundingSeconds' needs to be equal to 'bucketMaxSpanSeconds'", "collMod")
	}
	return opts, nil
}

type timeSeriesOptionPresence struct {
	granularity bool
	span        bool
	rounding    bool
}

// decodeTimeSeriesOptions validates field types and required options without
// applying the cross-field constraints used when creating a collection.
func decodeTimeSeriesOptions(command string, value any) (backends.TimeSeriesOptions, timeSeriesOptionPresence, error) {
	field := command + ".timeseries"
	var presence timeSeriesOptionPresence
	seriesOptionError := func(code handlererrors.ErrorCode, message string) error {
		return handlererrors.NewCommandErrorMsgWithArgument(code, message, command)
	}
	var opts backends.TimeSeriesOptions
	doc, ok := value.(*types.Document)
	if !ok {
		return opts, presence, seriesOptionError(handlererrors.ErrTypeMismatch, fmt.Sprintf("BSON field '%s' is the wrong type '%s', expected type 'object'", field, handlerparams.AliasFromType(value)))
	}

	opts.ExpireAfterSeconds = -1
	var hasTime bool
	for _, key := range doc.Keys() {
		v, _ := doc.Get(key)
		if command == "collMod" && (key == "timeField" || key == "metaField") {
			return opts, presence, seriesOptionError(handlererrors.ErrFailedToParseInput,
				fmt.Sprintf("BSON field '%s.%s' is an unknown field.", field, key))
		}
		if _, isNull := v.(types.NullType); isNull {
			switch key {
			case "timeField", "metaField", "granularity", "bucketMaxSpanSeconds", "bucketRoundingSeconds":
				continue
			}
		}

		switch key {
		case "timeField", "metaField", "granularity":
			str, ok := v.(string)
			if !ok {
				return opts, presence, seriesOptionError(handlererrors.ErrTypeMismatch, fmt.Sprintf("BSON field '%s.%s' is the wrong type '%s', expected type 'string'", field, key, handlerparams.AliasFromType(v)))
			}

			switch key {
			case "timeField":
				opts.TimeField, hasTime = str, true
			case "metaField":
				opts.MetaField, opts.HasMetaField = str, true
			case "granularity":
				opts.Granularity, presence.granularity = str, true
			}

		case "bucketMaxSpanSeconds", "bucketRoundingSeconds":
			seconds, err := parseTimeSeriesBucketSeconds(command, key, v)
			if err != nil {
				return opts, presence, err
			}

			if key == "bucketMaxSpanSeconds" {
				opts.BucketMaxSpanSeconds, presence.span = seconds, true
			} else {
				opts.BucketRoundingSeconds, presence.rounding = seconds, true
			}

		default:
			return opts, presence, seriesOptionError(handlererrors.ErrFailedToParseInput, fmt.Sprintf("BSON field '%s.%s' is an unknown field.", field, key))
		}
	}

	if !hasTime && (command == "create" || command == "$out") {
		return opts, presence, seriesOptionError(handlererrors.ErrMissingField, fmt.Sprintf("BSON field '%s.timeField' is missing but a required field", field))
	}

	return opts, presence, nil
}

func timeSeriesGranularitySpan(command, granularity string) (int64, error) {
	switch granularity {
	case "seconds":
		return 3600, nil
	case "minutes":
		return 86400, nil
	case "hours":
		return 2592000, nil
	default:
		msg := fmt.Sprintf("Enumeration value '%s' for field '%s.timeseries.granularity' is not a valid value.", granularity, command)
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, command)
	}
}

func parseTimeSeriesBucketSeconds(command, key string, value any) (int64, error) {
	const maxSpan = 31536000
	optionError := func(code handlererrors.ErrorCode, message string) error {
		return handlererrors.NewCommandErrorMsgWithArgument(code, message, command)
	}
	var seconds int64
	switch v := value.(type) {
	case int32:
		seconds = int64(v)
	case int64:
		seconds = v
	case float64:
		if math.IsNaN(v) || v < math.MinInt64 || v >= float64(math.MaxInt64) {
			return 0, optionError(handlererrors.ErrBadValue, fmt.Sprintf("BSON field '%s' is out of range", key))
		}
		seconds = int64(v)
	default:
		msg := fmt.Sprintf("BSON field '%s.timeseries.%s' is the wrong type '%s', expected types '[decimal, long, int, double]'",
			command, key, handlerparams.AliasFromType(value))
		return 0, optionError(handlererrors.ErrTypeMismatch, msg)
	}

	if seconds < 1 {
		msg := fmt.Sprintf("BSON field '%s' value must be >= 1, actual value '%d'", key, seconds)
		return 0, optionError(handlererrors.ErrBadValue, msg)
	}
	if seconds > maxSpan {
		msg := fmt.Sprintf("BSON field '%s' value must be <= %d, actual value '%d'", key, maxSpan, seconds)
		return 0, optionError(handlererrors.ErrBadValue, msg)
	}
	return seconds, nil
}

func timeSeriesError(command string, code handlererrors.ErrorCode, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(code, message, command)
}

// parseTimeSeriesExpiration decodes the expiry in whole seconds.
func parseTimeSeriesExpiration(command string, value any, now time.Time) (int64, error) {
	var seconds int64
	limit := now.Unix()
	expirationError := func(code handlererrors.ErrorCode, message string) error {
		return handlererrors.NewCommandErrorMsgWithArgument(code, message, command)
	}

	switch v := value.(type) {
	case nil, types.NullType:
		if command == "create" {
			return -1, nil
		}
		return 0, expirationError(handlererrors.ErrTypeMismatch, "BSON field 'collMod.expireAfterSeconds' is the wrong type 'null', expected types '[']")
	case string:
		if command == "collMod" {
			if v == "off" {
				return -1, nil
			}
			msg := fmt.Sprintf("Invalid string value for the 'clusteredIndex::expireAfterSeconds' option. Got: '%s'. Accepted value is 'off'", v)
			return 0, expirationError(handlererrors.ErrInvalidOptions, msg)
		}
		return 0, expirationError(handlererrors.ErrTypeMismatch,
			"BSON field 'create.expireAfterSeconds' is the wrong type 'string', expected types '[double, int, long, decimal']")
	case int32:
		seconds = int64(v)
	case int64:
		seconds = v
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < math.MinInt64 || v >= float64(math.MaxInt64) {
			return 0, expirationError(handlererrors.ErrInvalidOptions, "TTL index 'expireAfterSeconds' is out of range")
		}
		seconds = int64(v)
	default:
		if command == "collMod" {
			msg := fmt.Sprintf("BSON field 'collMod.expireAfterSeconds' is the wrong type '%s', expected types '[']",
				handlerparams.AliasFromType(value))
			return 0, expirationError(handlererrors.ErrTypeMismatch, msg)
		}
		msg := fmt.Sprintf("BSON field 'create.expireAfterSeconds' is the wrong type '%s', expected types '[double, int, long, decimal']",
			handlerparams.AliasFromType(value))
		return 0, expirationError(handlererrors.ErrTypeMismatch, msg)
	}

	if seconds < 0 {
		return 0, expirationError(handlererrors.ErrInvalidOptions, "TTL index 'expireAfterSeconds' option cannot be less than 0")
	}
	if seconds > limit {
		msg := fmt.Sprintf("TTL index 'expireAfterSeconds' option cannot exceed time since last epoch (%ds) for time-series collections, found %d",
			limit, seconds)
		return 0, expirationError(handlererrors.ErrInvalidOptions, msg)
	}
	return seconds, nil
}
