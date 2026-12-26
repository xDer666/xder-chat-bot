package diagnostics

import (
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"strings"
)

const maxErrorDepth = 3

type diagnosticNameProvider interface {
	DiagnosticName() string
}

type diagnosticFieldsProvider interface {
	DiagnosticFields() map[string]any
}

type diagnosticStackProvider interface {
	Stack() string
}

type errorVisit struct {
	typ reflect.Type
	ptr uintptr
}

// DescribeError converts any error into a JSON-safe structure with name,
// message, stack, diagnostic fields, and a cause chain up to three levels deep.
// domain.DiagnosticError is recognized structurally without importing domain.
func DescribeError(err error) any {
	if err == nil {
		return nil
	}
	value := reflect.ValueOf(err)
	if !value.IsValid() || isNilReflect(value) {
		return nil
	}
	return describeError(err, make(map[errorVisit]struct{}), 0)
}

func describeError(err error, seen map[errorVisit]struct{}, depth int) any {
	if err == nil {
		return nil
	}
	value := reflect.ValueOf(err)
	if !value.IsValid() || isNilReflect(value) {
		return nil
	}
	if visit, ok := errorIdentity(value); ok {
		if _, exists := seen[visit]; exists {
			return "[Circular]"
		}
		seen[visit] = struct{}{}
	}

	name := fallbackErrorName(value)
	if provider, ok := err.(diagnosticNameProvider); ok {
		if provided, ok := safeStringMethod(provider.DiagnosticName); ok && strings.TrimSpace(provided) != "" {
			name = provided
		}
	}
	message, ok := safeErrorString(err)
	if !ok {
		message = "[error message unavailable]"
	}

	fields, hasFields := safeDiagnosticFields(err)
	stack := ""
	if hasFields {
		if provided, ok := fields["stack"].(string); ok && provided != "" {
			stack = provided
		}
	}
	if stack == "" {
		if provider, ok := err.(diagnosticStackProvider); ok {
			if provided, ok := safeStringMethod(provider.Stack); ok && provided != "" {
				stack = provided
			}
		}
	}
	if stack == "" {
		stack = string(debug.Stack())
	}
	cause := safeUnwrap(err)
	if isNilError(cause) {
		cause = nil
	}

	result := make(map[string]any, len(fields)+4)
	for key, fieldValue := range fields {
		if isSensitiveKey(key) {
			result[key] = "[REDACTED]"
			continue
		}
		if key == "name" || key == "message" || key == "stack" {
			continue
		}
		if key == "cause" && (depth >= maxErrorDepth || cause != nil) {
			continue
		}
		if child, ok := fieldValue.(error); ok && !isNilError(child) {
			if depth < maxErrorDepth {
				result[key] = describeError(child, seen, depth+1)
			} else {
				result[key] = limitedErrorMessage(child)
			}
			continue
		}
		result[key] = fieldValue
	}
	result["name"] = name
	result["message"] = message
	result["stack"] = stack

	if depth < maxErrorDepth && cause != nil {
		result["cause"] = describeError(cause, seen, depth+1)
	}
	return result
}

func isNilReflect(value reflect.Value) bool {
	if !value.IsValid() {
		return true
	}
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func isNilError(err error) bool {
	if err == nil {
		return true
	}
	value := reflect.ValueOf(err)
	return !value.IsValid() || isNilReflect(value)
}

func errorIdentity(value reflect.Value) (visit errorVisit, ok bool) {
	defer func() {
		if recover() != nil {
			visit = errorVisit{}
			ok = false
		}
	}()
	for value.Kind() == reflect.Interface {
		if value.IsNil() {
			return errorVisit{}, false
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return errorVisit{}, false
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if value.IsNil() {
			return errorVisit{}, false
		}
		return errorVisit{typ: value.Type(), ptr: value.Pointer()}, true
	default:
		return errorVisit{}, false
	}
}

func fallbackErrorName(value reflect.Value) string {
	typ := value.Type()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if name := typ.Name(); name != "" {
		return name
	}
	if name := typ.String(); name != "" {
		return name
	}
	return "Error"
}

func safeStringMethod(method func() string) (out string, ok bool) {
	defer func() {
		if recover() != nil {
			out = ""
			ok = false
		}
	}()
	out = method()
	ok = true
	return out, ok
}

func safeErrorString(err error) (out string, ok bool) {
	if err == nil {
		return "", false
	}
	defer func() {
		if recover() != nil {
			out = ""
			ok = false
		}
	}()
	out = err.Error()
	ok = true
	return out, ok
}

func limitedErrorMessage(err error) string {
	if message, ok := safeErrorString(err); ok {
		return message
	}
	return "[error message unavailable]"
}

func safeDiagnosticFields(err error) (fields map[string]any, ok bool) {
	provider, hasProvider := err.(diagnosticFieldsProvider)
	if !hasProvider {
		return nil, false
	}
	defer func() {
		if recover() != nil {
			fields = nil
			ok = false
		}
	}()
	fields = provider.DiagnosticFields()
	ok = true
	return fields, ok
}

func safeUnwrap(err error) (cause error) {
	defer func() {
		if recover() != nil {
			cause = nil
		}
	}()
	return errors.Unwrap(err)
}

func panicDetail(value any) (out string) {
	out = "<unknown>"
	defer func() {
		if recover() != nil {
			out = "<unknown>"
		}
	}()
	return fmt.Sprint(value)
}
