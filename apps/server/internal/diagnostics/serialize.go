package diagnostics

import (
	"bytes"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

var sensitiveKeyPattern = regexp.MustCompile(`(?i)^(?:api[_-]?key|authorization|cookie|set-cookie|password|secret)$`)

func isSensitiveKey(key string) bool {
	return sensitiveKeyPattern.MatchString(key)
}

type visitKey struct {
	typ      reflect.Type
	ptr      uintptr
	length   int
	capacity int
}

func (d *Diagnostics) serializeLocked(record Fields) (line string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			line = ""
			err = fmt.Errorf("serialize diagnostics: %s", panicDetail(recovered))
		}
	}()
	seen := make(map[visitKey]struct{})
	normalized := d.normalizeValue(reflect.ValueOf(record), seen, false)
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if marshalErr := encoder.Encode(normalized); marshalErr != nil {
		return "", marshalErr
	}
	return strings.TrimSuffix(buffer.String(), "\n"), nil
}

func (d *Diagnostics) normalizeValue(value reflect.Value, seen map[visitKey]struct{}, skipCustom bool) any {
	if !value.IsValid() {
		return nil
	}
	for value.Kind() == reflect.Interface {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
		if !value.IsValid() {
			return nil
		}
	}
	if isNilReflect(value) {
		return nil
	}

	var iface any
	if value.CanInterface() {
		iface = value.Interface()
	}

	if err, ok := iface.(error); ok {
		if err == nil || isNilError(err) {
			return nil
		}
		if visit, trackable := valueIdentity(value); trackable {
			if _, exists := seen[visit]; exists {
				return "[Circular]"
			}
			seen[visit] = struct{}{}
		}
		described := DescribeError(err)
		return d.normalizeValue(reflect.ValueOf(described), seen, false)
	}

	if number, ok := iface.(json.Number); ok {
		raw := string(number)
		if _, err := json.Marshal(number); err == nil {
			return number
		}
		return d.redactText(raw)
	}

	if !skipCustom {
		if marshaler, ok := iface.(json.Marshaler); ok {
			raw, marshalErr := safeMarshalJSON(marshaler)
			if marshalErr == nil {
				if decoded, decodeErr := decodeJSONValue(raw); decodeErr == nil {
					return d.normalizeValue(reflect.ValueOf(decoded), seen, false)
				}
			}
			return d.normalizeValue(value, seen, true)
		}
		if textMarshaler, ok := iface.(encoding.TextMarshaler); ok {
			if raw, textErr := safeMarshalText(textMarshaler); textErr == nil {
				return d.redactText(string(raw))
			}
		}
	}

	switch value.Kind() {
	case reflect.Bool:
		return value.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return value.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return value.Uint()
	case reflect.Float32, reflect.Float64:
		number := value.Float()
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return nil
		}
		return number
	case reflect.Complex64, reflect.Complex128:
		return d.redactText(fmt.Sprint(value.Complex()))
	case reflect.String:
		return d.redactText(value.String())
	case reflect.Slice:
		return d.normalizeSlice(value, seen)
	case reflect.Array:
		out := make([]any, value.Len())
		for index := 0; index < value.Len(); index++ {
			out[index] = d.normalizeValue(value.Index(index), seen, false)
		}
		return out
	case reflect.Map:
		return d.normalizeMap(value, seen)
	case reflect.Struct:
		return d.normalizeStruct(value, seen)
	case reflect.Pointer:
		if isScalarKind(value.Type().Elem().Kind()) {
			return d.normalizeValue(value.Elem(), seen, false)
		}
		key := visitKey{typ: value.Type(), ptr: value.Pointer()}
		if _, exists := seen[key]; exists {
			return "[Circular]"
		}
		seen[key] = struct{}{}
		return d.normalizeValue(value.Elem(), seen, false)
	default:
		return nil
	}
}

func valueIdentity(value reflect.Value) (visit visitKey, ok bool) {
	defer func() {
		if recover() != nil {
			visit = visitKey{}
			ok = false
		}
	}()
	if !value.IsValid() {
		return visitKey{}, false
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Chan, reflect.Func:
		if value.IsNil() {
			return visitKey{}, false
		}
		return visitKey{typ: value.Type(), ptr: value.Pointer()}, true
	case reflect.Slice:
		if value.IsNil() {
			return visitKey{}, false
		}
		return visitKey{typ: value.Type(), ptr: value.Pointer(), length: value.Len(), capacity: value.Cap()}, true
	default:
		return visitKey{}, false
	}
}

func isScalarKind(kind reflect.Kind) bool {
	switch kind {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.String:
		return true
	default:
		return false
	}
}

func (d *Diagnostics) normalizeSlice(value reflect.Value, seen map[visitKey]struct{}) any {
	if value.Len() == 0 {
		return []any{}
	}
	if value.Type().Elem().Kind() == reflect.Uint8 {
		buf := make([]byte, value.Len())
		for index := range buf {
			buf[index] = byte(value.Index(index).Uint())
		}
		return d.redactText(base64.StdEncoding.EncodeToString(buf))
	}
	key := visitKey{typ: value.Type(), ptr: value.Pointer(), length: value.Len(), capacity: value.Cap()}
	if _, exists := seen[key]; exists {
		return "[Circular]"
	}
	seen[key] = struct{}{}
	out := make([]any, value.Len())
	for index := 0; index < value.Len(); index++ {
		out[index] = d.normalizeValue(value.Index(index), seen, false)
	}
	return out
}

func (d *Diagnostics) normalizeMap(value reflect.Value, seen map[visitKey]struct{}) any {
	if value.Len() == 0 {
		return map[string]any{}
	}
	key := visitKey{typ: value.Type(), ptr: value.Pointer()}
	if _, exists := seen[key]; exists {
		return "[Circular]"
	}
	seen[key] = struct{}{}
	out := make(map[string]any, value.Len())
	iter := value.MapRange()
	for iter.Next() {
		name := mapKeyString(iter.Key())
		if isSensitiveKey(name) {
			out[name] = "[REDACTED]"
			continue
		}
		out[name] = d.normalizeValue(iter.Value(), seen, false)
	}
	return out
}

func mapKeyString(key reflect.Value) string {
	for key.Kind() == reflect.Interface {
		if key.IsNil() {
			return ""
		}
		key = key.Elem()
	}
	if !key.IsValid() {
		return ""
	}
	if key.Kind() == reflect.String {
		return key.String()
	}
	if key.CanInterface() {
		if textMarshaler, ok := key.Interface().(encoding.TextMarshaler); ok {
			if raw, err := safeMarshalText(textMarshaler); err == nil {
				return string(raw)
			}
		}
	}
	switch key.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(key.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(key.Uint(), 10)
	default:
		return safeReflectSprint(key)
	}
}

func safeReflectSprint(value reflect.Value) (out string) {
	out = "<unprintable>"
	if !value.IsValid() || !value.CanInterface() {
		return out
	}
	defer func() {
		if recover() != nil {
			out = "<unprintable>"
		}
	}()
	return fmt.Sprint(value.Interface())
}

func (d *Diagnostics) normalizeStruct(value reflect.Value, seen map[visitKey]struct{}) any {
	out := make(map[string]any)
	for _, field := range reflect.VisibleFields(value.Type()) {
		if field.Anonymous {
			embedded := field.Type
			for embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				tagName := field.Tag.Get("json")
				if comma := strings.IndexByte(tagName, ','); comma >= 0 {
					tagName = tagName[:comma]
				}
				if tagName == "" || tagName == "-" {
					continue
				}
			}
		}
		if !field.IsExported() {
			continue
		}
		name := field.Name
		var options []string
		if tag := field.Tag.Get("json"); tag != "" {
			parts := strings.Split(tag, ",")
			if parts[0] == "-" {
				continue
			}
			if parts[0] != "" {
				name = parts[0]
			}
			options = parts[1:]
		}
		fieldValue, ok := fieldByIndex(value, field.Index)
		if !ok {
			continue
		}
		if hasOption(options, "omitempty") && isEmptyJSONValue(fieldValue) {
			continue
		}
		if hasOption(options, "omitzero") && fieldValue.IsValid() && fieldValue.IsZero() {
			continue
		}
		if isSensitiveKey(name) {
			out[name] = "[REDACTED]"
			continue
		}
		if hasOption(options, "string") {
			if encoded, ok := encodeJSONStringOption(fieldValue); ok {
				out[name] = d.redactText(encoded)
				continue
			}
		}
		out[name] = d.normalizeValue(fieldValue, seen, false)
	}
	return out
}

func fieldByIndex(value reflect.Value, index []int) (reflect.Value, bool) {
	for position, fieldIndex := range index {
		if position > 0 {
			for value.Kind() == reflect.Pointer {
				if value.IsNil() {
					return reflect.Value{}, false
				}
				value = value.Elem()
			}
		}
		if value.Kind() != reflect.Struct || fieldIndex < 0 || fieldIndex >= value.NumField() {
			return reflect.Value{}, false
		}
		value = value.Field(fieldIndex)
	}
	return value, value.IsValid()
}

func hasOption(options []string, target string) bool {
	for _, option := range options {
		if option == target {
			return true
		}
	}
	return false
}

func isEmptyJSONValue(value reflect.Value) bool {
	if !value.IsValid() {
		return true
	}
	switch value.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return value.Len() == 0
	case reflect.Bool:
		return !value.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return value.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return value.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return value.Float() == 0
	case reflect.Interface, reflect.Pointer:
		return value.IsNil()
	default:
		return false
	}
}

func encodeJSONStringOption(value reflect.Value) (string, bool) {
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			return "", false
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return "", false
	}
	switch value.Kind() {
	case reflect.Bool:
		return strconv.FormatBool(value.Bool()), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(value.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(value.Uint(), 10), true
	case reflect.Float32, reflect.Float64:
		number := value.Float()
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return "", false
		}
		bitSize := 64
		if value.Kind() == reflect.Float32 {
			bitSize = 32
		}
		return strconv.FormatFloat(number, 'g', -1, bitSize), true
	case reflect.String:
		encoded, err := json.Marshal(value.String())
		if err != nil {
			return "", false
		}
		return string(encoded), true
	default:
		return "", false
	}
}

func safeMarshalJSON(marshaler json.Marshaler) (raw []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			raw = nil
			err = fmt.Errorf("MarshalJSON panic: %s", panicDetail(recovered))
		}
	}()
	raw, err = marshaler.MarshalJSON()
	return raw, err
}

func safeMarshalText(marshaler encoding.TextMarshaler) (raw []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			raw = nil
			err = fmt.Errorf("MarshalText panic: %s", panicDetail(recovered))
		}
	}()
	raw, err = marshaler.MarshalText()
	return raw, err
}

func decodeJSONValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("multiple JSON values")
		}
		return nil, err
	}
	return value, nil
}
