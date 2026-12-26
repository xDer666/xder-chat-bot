// Package memory implements the local XDer Memory HTTP adapter.
package memory

import (
	"bytes"
	"encoding/json"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultMemoryURL = "http://127.0.0.1:4313"
	defaultMaxResults = 5
	defaultMaxChars   = 1800
	defaultTimeoutMs  = 1500
)

// Settings configures the memory adapter. Zero values are not treated as
// defaults by NewClient; use ReadSettings to load the persisted defaults.
type Settings struct {
	Enabled    bool
	URL        string
	MaxResults int
	MaxChars   int
	TimeoutMs  int
}

func defaultSettings() Settings {
	return Settings{
		Enabled:    false,
		URL:        defaultMemoryURL,
		MaxResults: defaultMaxResults,
		MaxChars:   defaultMaxChars,
		TimeoutMs:  defaultTimeoutMs,
	}
}

// ReadSettings loads memory-settings.json from dataDir, tolerating missing or
// malformed files, and then applies XDER_MEMORY_ENABLED and XDER_MEMORY_URL.
func ReadSettings(dataDir string) Settings {
	settings := defaultSettings()
	data, err := os.ReadFile(filepath.Join(dataDir, "memory-settings.json"))
	if err == nil {
		if parsed, ok := parseSettings(data); ok {
			settings = parsed
		}
	}
	applyEnvironmentOverrides(&settings)
	return settings
}

func parseSettings(data []byte) (Settings, bool) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return Settings{}, false
	}

	requestedURL := ""
	if rawURL, ok := raw["url"]; ok {
		var value string
		if err := json.Unmarshal(rawURL, &value); err == nil {
			requestedURL = trimECMAScriptSpace(value)
		}
	}

	normalizedURL := defaultMemoryURL
	urlValid := true
	if requestedURL != "" {
		var ok bool
		normalizedURL, ok = normalizeMemoryURL(requestedURL)
		if !ok {
			normalizedURL = defaultMemoryURL
			urlValid = false
		}
	}

	enabled := false
	if rawEnabled, ok := raw["enabled"]; ok {
		var value bool
		// A non-boolean or null value leaves enabled false, matching `=== true`.
		if err := json.Unmarshal(rawEnabled, &value); err == nil {
			enabled = value
		}
	}

	return Settings{
		Enabled:    enabled && urlValid,
		URL:        normalizedURL,
		MaxResults: boundedInteger(raw["maxResults"], defaultMaxResults, 1, 10),
		MaxChars:   boundedInteger(raw["maxChars"], defaultMaxChars, 400, 4000),
		TimeoutMs:  boundedInteger(raw["timeoutMs"], defaultTimeoutMs, 250, 5000),
	}, true
}

// boundedInteger accepts only finite JSON numbers with integral values inside
// [min, max]. Invalid, fractional, and out-of-range values use the fallback.
func boundedInteger(raw json.RawMessage, fallback, min, max int) int {
	if len(raw) == 0 {
		return fallback
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return fallback
	}
	number, ok := value.(json.Number)
	if !ok {
		return fallback
	}
	parsed, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) ||
		math.Trunc(parsed) != parsed || parsed < float64(min) || parsed > float64(max) {
		return fallback
	}
	return int(parsed)
}

func applyEnvironmentOverrides(settings *Settings) {
	if flag, ok := os.LookupEnv("XDER_MEMORY_ENABLED"); ok {
		switch strings.ToLower(trimECMAScriptSpace(flag)) {
		case "0", "false", "off", "no":
			settings.Enabled = false
		case "1", "true", "on", "yes":
			settings.Enabled = true
		}
	}

	if explicit := trimECMAScriptSpace(os.Getenv("XDER_MEMORY_URL")); explicit != "" {
		if normalized, ok := normalizeMemoryURL(explicit); ok {
			settings.URL = normalized
		} else {
			// Match the legacy behavior: an invalid environment URL disables the
			// memory service but does not overwrite the previously loaded URL.
			settings.Enabled = false
		}
	}
}

// normalizeMemoryURL returns a canonical loopback HTTP origin. Credentials,
// queries, fragments, and non-root paths are not origins and are rejected.
func normalizeMemoryURL(value string) (string, bool) {
	trimmed := trimECMAScriptSpace(value)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Opaque != "" {
		return "", false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawFragment != "" {
		return "", false
	}
	if (parsed.Path != "" && parsed.Path != "/") || (parsed.RawPath != "" && parsed.RawPath != "/") {
		return "", false
	}

	host := strings.ToLower(parsed.Hostname())
	canonicalHost := ""
	if ipv4, ok := normalizeIPv4Host(host); ok {
		if ipv4 == "127.0.0.1" {
			canonicalHost = ipv4
		}
	} else {
		switch host {
		case "localhost":
			canonicalHost = host
		case "::1":
			canonicalHost = "[::1]"
		default:
			// WHATWG URL parsing canonicalizes alternate spellings of IPv6 ::1.
			if strings.Contains(host, ":") {
				if ip := net.ParseIP(host); ip != nil && ip.To4() == nil && ip.Equal(net.IPv6loopback) {
					canonicalHost = "[::1]"
				}
			}
		}
	}
	if canonicalHost == "" {
		return "", false
	}

	port := parsed.Port()
	if port != "" {
		for _, r := range port {
			if r < '0' || r > '9' {
				return "", false
			}
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 0 || portNumber > 65535 {
			return "", false
		}
		if portNumber == 80 {
			port = ""
		} else {
			port = strconv.Itoa(portNumber)
		}
	}

	origin := "http://" + canonicalHost
	if port != "" {
		origin += ":" + port
	}
	return origin, true
}

// normalizeIPv4Host implements the WHATWG IPv4 parser used for hosts ending in
// a number. It supports shortened addresses, decimal integers, octal parts,
// hexadecimal parts, and a single trailing empty part.
func normalizeIPv4Host(host string) (string, bool) {
	parts := strings.Split(host, ".")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 || len(parts) > 4 {
		return "", false
	}

	numbers := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" {
			return "", false
		}
		number, ok := parseIPv4Number(part)
		if !ok {
			return "", false
		}
		numbers[i] = number
	}
	for i := 0; i < len(numbers)-1; i++ {
		if numbers[i] > 255 {
			return "", false
		}
	}
	last := numbers[len(numbers)-1]
	limit := uint64(1) << uint(8*(5-len(numbers)))
	if last >= limit {
		return "", false
	}

	address := last
	for i := 0; i < len(numbers)-1; i++ {
		address += numbers[i] << uint(8*(3-i))
	}
	return formatIPv4(address), true
}

func parseIPv4Number(input string) (uint64, bool) {
	if input == "" {
		return 0, false
	}
	radix := 10
	digits := input
	if len(input) >= 2 && input[0] == '0' && (input[1] == 'x' || input[1] == 'X') {
		radix = 16
		digits = input[2:]
	} else if len(input) >= 2 && input[0] == '0' {
		radix = 8
		digits = input[1:]
	}
	if digits == "" {
		return 0, true
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		valid := false
		switch radix {
		case 8:
			valid = c >= '0' && c <= '7'
		case 10:
			valid = c >= '0' && c <= '9'
		case 16:
			valid = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		}
		if !valid {
			return 0, false
		}
	}
	number, err := strconv.ParseUint(digits, radix, 64)
	if err != nil {
		return 0, false
	}
	return number, true
}

func formatIPv4(address uint64) string {
	return strconv.FormatUint((address>>24)&0xff, 10) + "." +
		strconv.FormatUint((address>>16)&0xff, 10) + "." +
		strconv.FormatUint((address>>8)&0xff, 10) + "." +
		strconv.FormatUint(address&0xff, 10)
}
