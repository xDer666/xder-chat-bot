package plugin

import "fmt"

// ConfigOption is one selectable value for a plugin config field.
type ConfigOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ConfigField is the declarative, typed configuration contract of a plugin.
// It is rendered by the host settings UI and validated before persistence.
type ConfigField struct {
	Key             string         `json:"key"`
	Label           string         `json:"label"`
	Description     string         `json:"description,omitempty"`
	Type            string         `json:"type"` // boolean | string | number | select
	Default         any            `json:"default,omitempty"`
	Options         []ConfigOption `json:"options,omitempty"`
	Group           string         `json:"group,omitempty"`
	Advanced        bool           `json:"advanced,omitempty"`
	Secret          bool           `json:"secret,omitempty"`
	RestartRequired bool           `json:"restartRequired,omitempty"`
	Min             *float64       `json:"min,omitempty"`
	Max             *float64       `json:"max,omitempty"`
	Placeholder     string         `json:"placeholder,omitempty"`
}

// DefaultConfig returns a fresh map containing every declared default.
func DefaultConfig(fields []ConfigField) map[string]any {
	out := make(map[string]any, len(fields))
	for _, field := range fields {
		if field.Default != nil {
			out[field.Key] = field.Default
		}
	}
	return out
}

// ConfigValueTypeError describes a rejected configuration value.
type ConfigValueTypeError struct {
	Key      string
	Expected string
}

func (e *ConfigValueTypeError) Error() string {
	return fmt.Sprintf("config %s must be %s", e.Key, e.Expected)
}

// NormalizeConfig merges defaults, previous values and input, then validates
// every key and type. A blank secret means “keep the previously stored value”.
func NormalizeConfig(fields []ConfigField, input, previous map[string]any) (map[string]any, error) {
	known := make(map[string]ConfigField, len(fields))
	for _, f := range fields {
		known[f.Key] = f
	}
	for key := range input {
		if _, ok := known[key]; !ok {
			return nil, fmt.Errorf("unknown config key %q", key)
		}
	}
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		value, provided := input[f.Key]
		if !provided {
			if old, ok := previous[f.Key]; ok {
				value = old
			} else {
				value = f.Default
			}
		}
		if f.Secret {
			if provided {
				if s, ok := value.(string); ok && (s == "" || s == "********") {
					if old, exists := previous[f.Key]; exists {
						value = old
					} else {
						value = f.Default
					}
				}
			}
		}
		if value == nil {
			if f.Default != nil {
				value = f.Default
			} else {
				return nil, fmt.Errorf("config %s is required", f.Key)
			}
		}
		normalized, err := normalizeConfigValue(f, value)
		if err != nil {
			return nil, err
		}
		out[f.Key] = normalized
	}
	return out, nil
}

func normalizeConfigValue(field ConfigField, value any) (any, error) {
	switch field.Type {
	case "boolean":
		v, ok := value.(bool)
		if !ok {
			return nil, &ConfigValueTypeError{Key: field.Key, Expected: "boolean"}
		}
		return v, nil
	case "string", "secret":
		v, ok := value.(string)
		if !ok {
			return nil, &ConfigValueTypeError{Key: field.Key, Expected: "string"}
		}
		return v, nil
	case "number":
		var v float64
		switch n := value.(type) {
		case float64:
			v = n
		case float32:
			v = float64(n)
		case int:
			v = float64(n)
		case int64:
			v = float64(n)
		default:
			return nil, &ConfigValueTypeError{Key: field.Key, Expected: "number"}
		}
		if field.Min != nil && v < *field.Min {
			return nil, fmt.Errorf("config %s is below minimum %v", field.Key, *field.Min)
		}
		if field.Max != nil && v > *field.Max {
			return nil, fmt.Errorf("config %s is above maximum %v", field.Key, *field.Max)
		}
		return v, nil
	case "select":
		v, ok := value.(string)
		if !ok {
			return nil, &ConfigValueTypeError{Key: field.Key, Expected: "select value"}
		}
		for _, option := range field.Options {
			if option.Value == v {
				return v, nil
			}
		}
		return nil, fmt.Errorf("config %s has unsupported value %q", field.Key, v)
	default:
		return nil, fmt.Errorf("config %s has unsupported schema type %q", field.Key, field.Type)
	}
}

// RedactConfig removes secret values for browser responses while keeping a
// boolean marker that a value is stored.
func RedactConfig(fields []ConfigField, values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for _, f := range fields {
		if v, ok := values[f.Key]; ok {
			if f.Secret {
				if s, _ := v.(string); s != "" {
					out[f.Key] = "********"
				}
			} else {
				out[f.Key] = v
			}
		}
	}
	return out
}
