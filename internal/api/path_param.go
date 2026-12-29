package api

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"

	"github.com/oapi-codegen/runtime"
)

// CheckPathParam returns an error unless value can be one URL path segment.
//
// Escaping handles `/`, `?`, `#` and `%`, but leaves `.` and `..` as they are,
// and resolving the request URL turns those into a climb up the path: a
// persona ID of `..` would reach another route. Empty IDs and IDs with control
// characters are refused too, as the Python and Node SDKs do.
func CheckPathParam(value string) error {
	if value == "" || value == "." || value == ".." {
		return fmt.Errorf("invalid path parameter %q: an ID cannot be empty, '.' or '..'", value)
	}
	for _, r := range value {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return fmt.Errorf("invalid path parameter %q: an ID cannot contain control characters", value)
		}
	}
	return nil
}

// PathSegment returns value, checked by CheckPathParam, escaped as exactly one
// URL path segment.
func PathSegment(value string) (string, error) {
	if err := CheckPathParam(value); err != nil {
		return "", err
	}
	return url.PathEscape(value), nil
}

// styleParam is runtime.StyleParamWithLocation with CheckPathParam applied to
// path parameters. scripts/generate.sh points every generated path parameter
// at it.
func styleParam(style string, explode bool, name string, location runtime.ParamLocation, value interface{}) (string, error) {
	if location == runtime.ParamLocationPath {
		if v := reflect.ValueOf(value); v.Kind() == reflect.String {
			if err := CheckPathParam(v.String()); err != nil {
				return "", fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	return runtime.StyleParamWithLocation(style, explode, name, location, value)
}

// hasDotSegment reports whether an escaped URL path holds a `.` or `..`
// segment, counting `%2e` as a dot since servers may decode it before routing.
func hasDotSegment(escapedPath string) bool {
	for _, segment := range strings.Split(escapedPath, "/") {
		dots := strings.ReplaceAll(strings.ToLower(segment), "%2e", ".")
		if dots == "." || dots == ".." {
			return true
		}
	}
	return false
}
