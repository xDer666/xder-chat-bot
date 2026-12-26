// Package config reads the server's environment-based configuration and
// validates model connection settings. The behaviour mirrors src/config.ts.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"xder-chat-bot/server/internal/domain"
)

// ModelConfig is the resolved runtime model configuration. OpenAI-only fields
// are empty in mock mode.
type ModelConfig struct {
	Mode     domain.ModelMode
	BaseURL  string
	Endpoint string
	Model    string
	APIKey   string
}

// ModelConfigError marks user-correctable model settings; API handlers map it
// to HTTP 400.
type ModelConfigError struct {
	Message string
}

// Error implements error. A value receiver lets both ModelConfigError and
// *ModelConfigError satisfy error; validation returns the pointer form.
func (e ModelConfigError) Error() string {
	return e.Message
}

func modelConfigError(message string) error {
	return &ModelConfigError{Message: message}
}

const (
	errInvalidAPIBase = "API base must be an absolute URL without credentials, query, or fragment"
	errHTTPSRequired  = "API base must use HTTPS (HTTP is allowed for loopback only)"
	errMissingModel   = "Model name is required in OpenAI mode"
	errInvalidAPIKey  = "API key is not a valid header value"
)

var absoluteAuthorityPattern = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://([^/\\?#]+)`)

// isECMAScriptWhitespace matches the whitespace removed by String.prototype.trim
// and collapsed by /\s+/ in the TypeScript implementation. In particular it
// includes U+FEFF and excludes U+0085.
func isECMAScriptWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\ufeff', '\u2028', '\u2029':
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

func trimJS(s string) string {
	return strings.TrimFunc(s, isECMAScriptWhitespace)
}

func isSingleDotSegment(segment string) bool {
	switch strings.ToLower(segment) {
	case ".", "%2e":
		return true
	default:
		return false
	}
}

func isDoubleDotSegment(segment string) bool {
	switch strings.ToLower(segment) {
	case "..", ".%2e", "%2e.", "%2e%2e":
		return true
	default:
		return false
	}
}

// normalizeEscapedURLPath applies the WHATWG path dot-segment rules to an
// already-escaped path: single-dot segments disappear, double-dot segments pop
// the previous segment, duplicate slashes and trailing directory slashes are
// preserved, and percent-encoded separators such as %2F stay inside a segment.
func normalizeEscapedURLPath(path string) string {
	if path == "" {
		return "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	rawSegments := strings.Split(path[1:], "/")
	segments := make([]string, 0, len(rawSegments))
	trailingSlash := strings.HasSuffix(path, "/")
	for index, segment := range rawSegments {
		last := index == len(rawSegments)-1
		switch {
		case isSingleDotSegment(segment):
			if last {
				trailingSlash = true
			}
		case isDoubleDotSegment(segment):
			if len(segments) > 0 {
				segments = segments[:len(segments)-1]
			}
			if last {
				trailingSlash = true
			}
		default:
			segments = append(segments, segment)
		}
	}
	normalized := "/" + strings.Join(segments, "/")
	if trailingSlash && !strings.HasSuffix(normalized, "/") {
		normalized += "/"
	}
	return normalized
}

func isASCIIHexDigit(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

// endsInANumber mirrors the WHATWG "ends in a number" host check: a final
// decimal label or a final 0x-prefixed hexadecimal label triggers IPv4 parsing.
func endsInANumber(label string) bool {
	if label == "" {
		return false
	}
	if len(label) >= 2 && label[0] == '0' && (label[1] == 'x' || label[1] == 'X') {
		if len(label) == 2 {
			return false
		}
		for index := 2; index < len(label); index++ {
			if !isASCIIHexDigit(label[index]) {
				return false
			}
		}
		return true
	}
	for index := 0; index < len(label); index++ {
		if label[index] < '0' || label[index] > '9' {
			return false
		}
	}
	return true
}

const maxIPv4Address = uint64(0xffffffff)

// parseIPv4Number implements the WHATWG IPv4 number parser, including decimal,
// octal (leading zero), and 0x-prefixed hexadecimal forms.
func parseIPv4Number(part string) (uint64, error) {
	if part == "" {
		return 0, errors.New("invalid IPv4 host")
	}
	digits := part
	base := uint64(10)
	if len(part) >= 2 && part[0] == '0' && (part[1] == 'x' || part[1] == 'X') {
		base = 16
		digits = part[2:]
	} else if len(part) >= 2 && part[0] == '0' {
		base = 8
		digits = part[1:]
	}
	if digits == "" {
		return 0, errors.New("invalid IPv4 host")
	}
	var value uint64
	for index := 0; index < len(digits); index++ {
		var digit uint64
		character := digits[index]
		switch {
		case character >= '0' && character <= '9':
			digit = uint64(character - '0')
		case character >= 'a' && character <= 'f':
			digit = uint64(character-'a') + 10
		case character >= 'A' && character <= 'F':
			digit = uint64(character-'A') + 10
		default:
			return 0, errors.New("invalid IPv4 host")
		}
		if digit >= base || value > (maxIPv4Address-digit)/base {
			return 0, errors.New("invalid IPv4 host")
		}
		value = value*base + digit
	}
	return value, nil
}

// normalizeIPv4Host converts WHATWG shorthand IPv4 forms such as 127.1,
// 2130706433, and 0x7f000001 to their canonical dotted-decimal representation.
// The bool reports whether the host was recognized as IPv4; an error means it
// looked numeric but violated IPv4 syntax or range constraints.
func normalizeIPv4Host(host string) (string, bool, error) {
	if host == "" || strings.Contains(host, ":") {
		return "", false, nil
	}
	parts := strings.Split(host, ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 || !endsInANumber(parts[len(parts)-1]) {
		return "", false, nil
	}
	if len(parts) > 4 {
		return "", true, errors.New("invalid IPv4 host")
	}
	numbers := make([]uint64, 0, len(parts))
	for _, part := range parts {
		number, err := parseIPv4Number(part)
		if err != nil {
			return "", true, err
		}
		numbers = append(numbers, number)
	}
	for index := 0; index < len(numbers)-1; index++ {
		if numbers[index] > 255 {
			return "", true, errors.New("invalid IPv4 host")
		}
	}
	address := numbers[len(numbers)-1]
	for index := 0; index < len(numbers)-1; index++ {
		address += numbers[index] * (uint64(1) << (8 * (3 - index)))
	}
	if address > maxIPv4Address {
		return "", true, errors.New("invalid IPv4 host")
	}
	return fmt.Sprintf("%d.%d.%d.%d", byte(address>>24), byte(address>>16), byte(address>>8), byte(address)), true, nil
}

func isASCIIAlpha(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// isAbsolutePath follows the host path semantics used by Node's path module.
// On Windows both drive-qualified and rooted (including UNC) paths are absolute.
func isAbsolutePath(goos, path string) bool {
	if goos == "windows" {
		if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") ||
			strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/") {
			return true
		}
		return len(path) >= 3 && isASCIIAlpha(path[0]) && path[1] == ':' &&
			(path[2] == '\\' || path[2] == '/')
	}
	return strings.HasPrefix(path, "/")
}

// readDataDirFor is split from ReadDataDir so platform default paths can be
// tested without changing the running host's OS.
func readDataDirFor(goos string, lookup func(string) (string, bool), home func() (string, error)) (string, error) {
	if value, ok := lookup("XDER_DATA_DIR"); ok {
		if !isAbsolutePath(goos, value) {
			return "", errors.New("XDER_DATA_DIR must be an absolute path")
		}
		return value, nil
	}

	switch goos {
	case "windows":
		base, ok := lookup("LOCALAPPDATA")
		if !ok || base == "" || !isAbsolutePath("windows", base) {
			homeDir, err := home()
			if err != nil {
				return "", err
			}
			base = filepath.Join(homeDir, "AppData", "Local")
		}
		return filepath.Join(base, "XDerChatBot"), nil
	case "darwin":
		homeDir, err := home()
		if err != nil {
			return "", err
		}
		return filepath.Join(homeDir, "Library", "Application Support", "XDerChatBot"), nil
	default:
		base, ok := lookup("XDG_DATA_HOME")
		if !ok || base == "" || !isAbsolutePath(goos, base) {
			homeDir, err := home()
			if err != nil {
				return "", err
			}
			base = filepath.Join(homeDir, ".local", "share")
		}
		return filepath.Join(base, "xder-chat-bot"), nil
	}
}

// ReadDataDir returns the persistent data directory derived from XDER_DATA_DIR
// or the platform default.
func ReadDataDir() (string, error) {
	return readDataDirFor(runtime.GOOS, os.LookupEnv, os.UserHomeDir)
}

// ReadPort parses XDER_PORT, which must be an ASCII integer from 1 to 65535.
func ReadPort() (int, error) {
	value, ok := os.LookupEnv("XDER_PORT")
	if !ok {
		value = "4310"
	}
	if value == "" {
		return 0, errors.New("XDER_PORT must be an integer from 1 to 65535")
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, errors.New("XDER_PORT must be an integer from 1 to 65535")
		}
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("XDER_PORT must be an integer from 1 to 65535")
	}
	return port, nil
}

// ReadLANEnabled reports whether LAN access is enabled. It is enabled unless
// XDER_LAN is 0 or false (case-insensitive, surrounding whitespace ignored).
func ReadLANEnabled() bool {
	value := strings.ToLower(trimJS(os.Getenv("XDER_LAN")))
	return value != "0" && value != "false"
}

// ReadListenHost returns the bind address matching ReadLANEnabled.
func ReadListenHost() string {
	if ReadLANEnabled() {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

func normalizedHTTPSFlag() string {
	value, ok := os.LookupEnv("XDER_HTTPS")
	if !ok {
		return ""
	}
	return strings.ToLower(trimJS(value))
}

// HTTPSDisabled reports whether HTTPS was explicitly disabled.
func HTTPSDisabled() bool {
	flag := normalizedHTTPSFlag()
	return flag == "0" || flag == "false"
}

// HTTPSForced reports whether missing certificates must be treated as an error.
func HTTPSForced() bool {
	flag := normalizedHTTPSFlag()
	return flag == "1" || flag == "true"
}

func certificateDirectory() (string, error) {
	if raw, ok := os.LookupEnv("XDER_TLS_DIR"); ok && raw != "" {
		absolute, err := filepath.Abs(raw)
		if err != nil {
			return "", fmt.Errorf("resolve XDER_TLS_DIR: %w", err)
		}
		return absolute, nil
	}
	dataDir, err := ReadDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dataDir, "certs"), nil
}

// CertificateDirectory returns an absolute TLS directory. XDER_TLS_DIR takes
// precedence over <dataDir>/certs. It returns "" when the environment is invalid;
// callers on the startup path should use localcert.Ensure, which reports why.
func CertificateDirectory() string {
	dir, err := certificateDirectory()
	if err != nil {
		return ""
	}
	return dir
}

func missingHTTPSResult(directory, flag string) ([]byte, []byte, bool, error) {
	if flag == "1" || flag == "true" {
		return nil, nil, false, fmt.Errorf(
			"HTTPS certificates are missing in %s. Run npm run cert:setup first.",
			directory,
		)
	}
	return nil, nil, false, nil
}

// ReadHTTPSOptions loads server.key and server.crt when HTTPS is not disabled.
// Missing certificates are allowed unless XDER_HTTPS explicitly forces HTTPS.
func ReadHTTPSOptions() (key, cert []byte, ok bool, err error) {
	flag := normalizedHTTPSFlag()
	if flag == "0" || flag == "false" {
		return nil, nil, false, nil
	}

	directory := ""
	if rawTLS, present := os.LookupEnv("XDER_TLS_DIR"); present && trimJS(rawTLS) != "" {
		// Match src/config.ts: a non-empty trimmed value is used verbatim.
		directory = rawTLS
	} else {
		dataDir, dataErr := ReadDataDir()
		if dataErr != nil {
			return nil, nil, false, dataErr
		}
		directory = filepath.Join(dataDir, "certs")
	}

	keyPath := filepath.Join(directory, "server.key")
	certPath := filepath.Join(directory, "server.crt")
	if _, statErr := os.Stat(keyPath); statErr != nil {
		return missingHTTPSResult(directory, flag)
	}
	if _, statErr := os.Stat(certPath); statErr != nil {
		return missingHTTPSResult(directory, flag)
	}
	key, err = os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, false, err
	}
	cert, err = os.ReadFile(certPath)
	if err != nil {
		return nil, nil, false, err
	}
	return key, cert, true, nil
}

// ReadModelConfig resolves the initial model configuration from XDER_MODEL_*.
func ReadModelConfig() (ModelConfig, error) {
	mode := "mock"
	if value, ok := os.LookupEnv("XDER_MODEL_MODE"); ok {
		mode = value
	}
	if mode == "mock" {
		return ModelConfig{Mode: domain.ModelModeMock}, nil
	}
	if mode != "openai" {
		return ModelConfig{}, errors.New("XDER_MODEL_MODE must be mock or openai")
	}

	baseURL, _ := os.LookupEnv("XDER_API_BASE")
	model, _ := os.LookupEnv("XDER_MODEL")
	var apiKey *string
	if value, ok := os.LookupEnv("XDER_API_KEY"); ok {
		key := value
		apiKey = &key
	}
	return ResolveModelConfig(domain.ModelSettingsRequest{
		Mode:    domain.ModelModeOpenAI,
		BaseURL: baseURL,
		Model:   model,
		APIKey:  apiKey,
	})
}

// validHeaderValue mirrors Node's validateHeaderValue: HTAB, visible ASCII,
// and obs-text (0x80-0xFF) are accepted; all other control characters and
// non-Latin-1 runes are rejected.
func validHeaderValue(value string) bool {
	for _, r := range value {
		if r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || r > 0xff {
			return false
		}
	}
	return true
}

// ResolveModelConfig validates and normalizes user-supplied model settings.
// Validation failures are returned as *ModelConfigError.
func ResolveModelConfig(req domain.ModelSettingsRequest) (ModelConfig, error) {
	if req.Mode == domain.ModelModeMock {
		return ModelConfig{Mode: domain.ModelModeMock}, nil
	}

	model := trimJS(req.Model)
	if model == "" {
		return ModelConfig{}, modelConfigError(errMissingModel)
	}

	base := trimJS(req.BaseURL)
	if strings.ContainsAny(base, "?#") {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	}

	// WHATWG URL treats backslashes as slashes in special schemes (http/https).
	// Normalizing before parsing preserves that behaviour and prevents authority
	// confusion from embedded backslashes.
	parseBase := base
	lowerBase := strings.ToLower(base)
	if strings.HasPrefix(lowerBase, "http://") || strings.HasPrefix(lowerBase, "https://") {
		parseBase = strings.ReplaceAll(parseBase, `\`, "/")
	}
	authority := absoluteAuthorityPattern.FindStringSubmatch(parseBase)
	if len(authority) < 2 || authority[1] == "" || strings.Contains(authority[1], "@") {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	}

	endpointURL, err := url.Parse(parseBase)
	if err != nil || endpointURL.Scheme == "" || endpointURL.Host == "" || endpointURL.Opaque != "" || endpointURL.User != nil {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	}
	hostname := strings.ToLower(endpointURL.Hostname())
	if hostname == "" {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	}
	if normalizedHost, isIPv4, hostErr := normalizeIPv4Host(hostname); hostErr != nil {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	} else if isIPv4 {
		hostname = normalizedHost
	}
	portNumber := -1
	if port := endpointURL.Port(); port != "" {
		number, portErr := strconv.Atoi(port)
		if portErr != nil || number < 0 || number > 65535 {
			return ModelConfig{}, modelConfigError(errInvalidAPIBase)
		}
		portNumber = number
	}

	scheme := strings.ToLower(endpointURL.Scheme)
	loopback := hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1"
	if scheme != "https" && !(loopback && scheme == "http") {
		return ModelConfig{}, modelConfigError(errHTTPSRequired)
	}

	host := hostname
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if portNumber >= 0 && !((scheme == "https" && portNumber == 443) || (scheme == "http" && portNumber == 80)) {
		host += ":" + strconv.Itoa(portNumber)
	}
	endpointURL.Scheme = scheme
	endpointURL.Host = host
	endpointURL.User = nil
	endpointURL.RawQuery = ""
	endpointURL.ForceQuery = false
	endpointURL.Fragment = ""
	endpointURL.RawFragment = ""
	escapedPath := endpointURL.EscapedPath()
	if escapedPath == "" {
		escapedPath = "/"
	}
	escapedPath = normalizeEscapedURLPath(escapedPath)
	decodedPath, decodeErr := url.PathUnescape(escapedPath)
	if decodeErr != nil {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	}
	endpointURL.Path = decodedPath
	endpointURL.RawPath = escapedPath
	baseURL := endpointURL.String()

	endpoint := *endpointURL
	escapedEndpointPath := strings.TrimRight(escapedPath, "/") + "/chat/completions"
	decodedEndpointPath, decodeErr := url.PathUnescape(escapedEndpointPath)
	if decodeErr != nil {
		return ModelConfig{}, modelConfigError(errInvalidAPIBase)
	}
	endpoint.Path = decodedEndpointPath
	endpoint.RawPath = escapedEndpointPath
	endpoint.RawQuery = ""
	endpoint.Fragment = ""

	apiKey := ""
	if req.APIKey != nil {
		apiKey = trimJS(*req.APIKey)
	}
	if apiKey != "" && !validHeaderValue(apiKey) {
		return ModelConfig{}, modelConfigError(errInvalidAPIKey)
	}

	return ModelConfig{
		Mode:     domain.ModelModeOpenAI,
		BaseURL:  baseURL,
		Endpoint: endpoint.String(),
		Model:    model,
		APIKey:   apiKey,
	}, nil
}

// ToModelSettingsRequest converts a resolved configuration back to the persisted
// request shape. Empty API keys are omitted.
func ToModelSettingsRequest(cfg ModelConfig) domain.ModelSettingsRequest {
	if cfg.Mode == domain.ModelModeMock {
		return domain.ModelSettingsRequest{Mode: domain.ModelModeMock}
	}
	request := domain.ModelSettingsRequest{
		Mode:    cfg.Mode,
		BaseURL: cfg.BaseURL,
		Model:   cfg.Model,
	}
	if cfg.APIKey != "" {
		key := cfg.APIKey
		request.APIKey = &key
	}
	return request
}

// PublicModelSettings hides the API key while reporting whether one is stored.
func PublicModelSettings(cfg ModelConfig) domain.ModelSettings {
	if cfg.Mode == domain.ModelModeMock {
		return domain.ModelSettings{Mode: domain.ModelModeMock, HasAPIKey: false}
	}
	return domain.ModelSettings{
		Mode:      cfg.Mode,
		BaseURL:   cfg.BaseURL,
		Model:     cfg.Model,
		HasAPIKey: cfg.APIKey != "",
	}
}

// DefaultVoiceRoot returns XDER_VOICE_DIR when set, otherwise dataDir/voice.
func DefaultVoiceRoot(dataDir string) string {
	if value, ok := os.LookupEnv("XDER_VOICE_DIR"); ok {
		if trimmed := trimJS(value); trimmed != "" {
			return trimmed
		}
	}
	return filepath.Join(dataDir, "voice")
}
