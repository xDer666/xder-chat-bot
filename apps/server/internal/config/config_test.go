package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func setTestEnv(t *testing.T, key string, value *string) {
	t.Helper()
	old, existed := os.LookupEnv(key)
	if value == nil {
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	} else if err := os.Setenv(key, *value); err != nil {
		t.Fatalf("set %s: %v", key, err)
	}
	t.Cleanup(func() {
		if existed {
			if err := os.Setenv(key, old); err != nil {
				t.Errorf("restore %s: %v", key, err)
			}
		} else if err := os.Unsetenv(key); err != nil {
			t.Errorf("restore %s: %v", key, err)
		}
	})
}

func strPtr(value string) *string { return &value }

func TestReadDataDirOverrideAndValidation(t *testing.T) {
	absolute := filepath.Join(t.TempDir(), "chat-data")
	setTestEnv(t, "XDER_DATA_DIR", strPtr(absolute))
	got, err := ReadDataDir()
	if err != nil {
		t.Fatalf("ReadDataDir() error = %v", err)
	}
	if got != absolute {
		t.Fatalf("ReadDataDir() = %q, want %q", got, absolute)
	}

	for _, value := range []string{"relative/data", "", "   "} {
		setTestEnv(t, "XDER_DATA_DIR", strPtr(value))
		if _, err := ReadDataDir(); err == nil || !strings.Contains(err.Error(), "absolute path") {
			t.Fatalf("ReadDataDir() with %q error = %v, want absolute path error", value, err)
		}
	}
}

func TestReadDataDirPlatformDefaults(t *testing.T) {
	const home = "/home/alice"
	homeFn := func() (string, error) { return home, nil }
	lookup := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			value, ok := values[key]
			return value, ok
		}
	}
	homeFnOnWindows := func() (string, error) { return `C:\Users\alice`, nil }

	cases := []struct {
		name   string
		goos   string
		lookup func(string) (string, bool)
		home   func() (string, error)
		want   string
	}{
		{
			name:   "windows local app data",
			goos:   "windows",
			lookup: lookup(map[string]string{"LOCALAPPDATA": `D:\Profiles\alice\AppData\Local`}),
			home:   homeFnOnWindows,
			want:   filepath.Join(`D:\Profiles\alice\AppData\Local`, "XDerChatBot"),
		},
		{
			name:   "windows fallback for relative local app data",
			goos:   "windows",
			lookup: lookup(map[string]string{"LOCALAPPDATA": "relative"}),
			home:   homeFnOnWindows,
			want:   filepath.Join(`C:\Users\alice`, "AppData", "Local", "XDerChatBot"),
		},
		{
			name:   "macOS application support",
			goos:   "darwin",
			lookup: lookup(nil),
			home:   homeFn,
			want:   filepath.Join(home, "Library", "Application Support", "XDerChatBot"),
		},
		{
			name:   "linux XDG data home",
			goos:   "linux",
			lookup: lookup(map[string]string{"XDG_DATA_HOME": "/var/lib/alice"}),
			home:   homeFn,
			want:   filepath.Join("/var/lib/alice", "xder-chat-bot"),
		},
		{
			name:   "linux fallback for relative XDG data home",
			goos:   "linux",
			lookup: lookup(map[string]string{"XDG_DATA_HOME": "relative"}),
			home:   homeFn,
			want:   filepath.Join(home, ".local", "share", "xder-chat-bot"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readDataDirFor(tc.goos, tc.lookup, tc.home)
			if err != nil {
				t.Fatalf("readDataDirFor() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("readDataDirFor() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadPort(t *testing.T) {
	setTestEnv(t, "XDER_PORT", nil)
	if got, err := ReadPort(); err != nil || got != 4310 {
		t.Fatalf("default ReadPort() = %d, %v; want 4310, nil", got, err)
	}
	for input, want := range map[string]int{"1": 1, "65535": 65535, "00080": 80} {
		setTestEnv(t, "XDER_PORT", strPtr(input))
		got, err := ReadPort()
		if err != nil || got != want {
			t.Fatalf("ReadPort(%q) = %d, %v; want %d, nil", input, got, err, want)
		}
	}
	for _, input := range []string{"", "0", "65536", "-1", "abc", "12.5", " 80", "999999999999999999999"} {
		setTestEnv(t, "XDER_PORT", strPtr(input))
		if _, err := ReadPort(); err == nil || err.Error() != "XDER_PORT must be an integer from 1 to 65535" {
			t.Fatalf("ReadPort(%q) error = %v", input, err)
		}
	}
}

func TestLANAndHTTPSFlags(t *testing.T) {
	setTestEnv(t, "XDER_LAN", nil)
	if !ReadLANEnabled() || ReadListenHost() != "0.0.0.0" {
		t.Fatal("LAN should be enabled by default")
	}
	for _, value := range []string{"0", "false", " FALSE "} {
		setTestEnv(t, "XDER_LAN", strPtr(value))
		if ReadLANEnabled() || ReadListenHost() != "127.0.0.1" {
			t.Fatalf("XDER_LAN=%q should disable LAN", value)
		}
	}
	for _, value := range []string{"1", "true", ""} {
		setTestEnv(t, "XDER_LAN", strPtr(value))
		if !ReadLANEnabled() {
			t.Fatalf("XDER_LAN=%q should enable LAN", value)
		}
	}

	setTestEnv(t, "XDER_HTTPS", nil)
	if HTTPSDisabled() || HTTPSForced() {
		t.Fatal("unset XDER_HTTPS should neither disable nor force HTTPS")
	}
	setTestEnv(t, "XDER_HTTPS", strPtr(" FALSE "))
	if !HTTPSDisabled() || HTTPSForced() {
		t.Fatal("XDER_HTTPS=false should disable HTTPS")
	}
	setTestEnv(t, "XDER_HTTPS", strPtr("TRUE"))
	if HTTPSDisabled() || !HTTPSForced() {
		t.Fatal("XDER_HTTPS=true should force HTTPS")
	}
	setTestEnv(t, "XDER_HTTPS", strPtr("1"))
	if !HTTPSForced() {
		t.Fatal("XDER_HTTPS=1 should force HTTPS")
	}
}

func TestReadHTTPSOptions(t *testing.T) {
	dir := t.TempDir()
	setTestEnv(t, "XDER_TLS_DIR", &dir)
	setTestEnv(t, "XDER_HTTPS", nil)

	key, cert, ok, err := ReadHTTPSOptions()
	if err != nil || ok || key != nil || cert != nil {
		t.Fatalf("missing certs non-forced = %q, %q, %v, %v", key, cert, ok, err)
	}

	setTestEnv(t, "XDER_HTTPS", strPtr("true"))
	if _, _, ok, err := ReadHTTPSOptions(); err == nil || ok || !strings.Contains(err.Error(), "HTTPS certificates are missing in") {
		t.Fatalf("missing certs forced = ok %v, err %v", ok, err)
	}
	setTestEnv(t, "XDER_HTTPS", strPtr("0"))
	if _, _, ok, err := ReadHTTPSOptions(); err != nil || ok {
		t.Fatalf("disabled HTTPS = ok %v, err %v", ok, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "server.key"), []byte("KEY-DATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.crt"), []byte("CERT-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	setTestEnv(t, "XDER_HTTPS", strPtr("true"))
	key, cert, ok, err = ReadHTTPSOptions()
	if err != nil || !ok || string(key) != "KEY-DATA" || string(cert) != "CERT-DATA" {
		t.Fatalf("ReadHTTPSOptions() = %q, %q, %v, %v", key, cert, ok, err)
	}
}

func TestCertificateDirectoryPrefersTLSOverride(t *testing.T) {
	dir := t.TempDir()
	setTestEnv(t, "XDER_TLS_DIR", &dir)
	got, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if directory := CertificateDirectory(); directory != got {
		t.Fatalf("CertificateDirectory() = %q, want %q", directory, got)
	}
	dataDir := t.TempDir()
	setTestEnv(t, "XDER_TLS_DIR", nil)
	setTestEnv(t, "XDER_DATA_DIR", &dataDir)
	if directory := CertificateDirectory(); directory != filepath.Join(dataDir, "certs") {
		t.Fatalf("CertificateDirectory() fallback = %q", directory)
	}
}

func TestDefaultVoiceRoot(t *testing.T) {
	setTestEnv(t, "XDER_VOICE_DIR", nil)
	if got := DefaultVoiceRoot("data"); got != filepath.Join("data", "voice") {
		t.Fatalf("DefaultVoiceRoot default = %q", got)
	}
	setTestEnv(t, "XDER_VOICE_DIR", strPtr("  custom-voice  "))
	if got := DefaultVoiceRoot("data"); got != "custom-voice" {
		t.Fatalf("DefaultVoiceRoot override = %q", got)
	}
	setTestEnv(t, "XDER_VOICE_DIR", strPtr("   "))
	if got := DefaultVoiceRoot("data"); got != filepath.Join("data", "voice") {
		t.Fatalf("DefaultVoiceRoot whitespace = %q", got)
	}
}

func TestResolveModelConfigValid(t *testing.T) {
	cases := []struct {
		name     string
		request  domain.ModelSettingsRequest
		wantMode domain.ModelMode
		wantBase string
		wantEnd  string
		wantKey  string
	}{
		{
			name:     "mock ignores fields",
			request:  domain.ModelSettingsRequest{Mode: domain.ModelModeMock, BaseURL: "not a url", APIKey: strPtr("secret")},
			wantMode: domain.ModelModeMock,
		},
		{
			name: "normalizes https base and key",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "  https://API.Example.com:443/v1/  ",
				Model: "  gpt-4o  ", APIKey: strPtr("  sk-test\t"),
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://api.example.com/v1/",
			wantEnd:  "https://api.example.com/v1/chat/completions",
			wantKey:  "sk-test",
		},
		{
			name: "root path gets slash",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com", Model: "m",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://api.example.com/",
			wantEnd:  "https://api.example.com/chat/completions",
		},
		{
			name: "normalizes path dot segments",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "https://example.com/a/../v1", Model: "m",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://example.com/v1",
			wantEnd:  "https://example.com/v1/chat/completions",
		},
		{
			name: "normalizes mixed dot segments and trailing dot",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "https://example.com/a/./b/../../v1/.", Model: "m",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://example.com/v1/",
			wantEnd:  "https://example.com/v1/chat/completions",
		},
		{
			name: "preserves percent-encoded slash in path",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "https://example.com/a%2Fb/v1", Model: "m",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://example.com/a%2Fb/v1",
			wantEnd:  "https://example.com/a%2Fb/v1/chat/completions",
		},
		{
			name: "normalizes encoded dot segments without decoding encoded slash",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "https://example.com/a%2Fb/%2e%2e/v1", Model: "m",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://example.com/v1",
			wantEnd:  "https://example.com/v1/chat/completions",
		},
		{
			name: "normalizes shortened ipv4 loopback",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://127.1:11434/v1", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://127.0.0.1:11434/v1",
			wantEnd:  "http://127.0.0.1:11434/v1/chat/completions",
		},
		{
			name: "normalizes integer ipv4 loopback",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://2130706433:11434/v1", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://127.0.0.1:11434/v1",
			wantEnd:  "http://127.0.0.1:11434/v1/chat/completions",
		},
		{
			name: "normalizes hexadecimal ipv4 loopback",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://0x7f000001:11434/v1", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://127.0.0.1:11434/v1",
			wantEnd:  "http://127.0.0.1:11434/v1/chat/completions",
		},
		{
			name: "normalizes trailing dot ipv4 loopback",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://127.0.0.1.:11434/v1", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://127.0.0.1:11434/v1",
			wantEnd:  "http://127.0.0.1:11434/v1/chat/completions",
		},
		{
			name: "loopback ipv4 with trailing separators",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://127.0.0.1:11434/v1///", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://127.0.0.1:11434/v1///",
			wantEnd:  "http://127.0.0.1:11434/v1/chat/completions",
		},
		{
			name: "localhost is case insensitive",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://LOCALHOST:1234", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://localhost:1234/",
			wantEnd:  "http://localhost:1234/chat/completions",
		},
		{
			name: "ipv6 loopback",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://[::1]:8080/v1", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://[::1]:8080/v1",
			wantEnd:  "http://[::1]:8080/v1/chat/completions",
		},
		{
			name: "default http port normalized",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "http://localhost:80/v1", Model: "local",
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "http://localhost/v1",
			wantEnd:  "http://localhost/v1/chat/completions",
		},
		{
			name: "whitespace key becomes empty",
			request: domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/v1", Model: "m", APIKey: strPtr(" \t "),
			},
			wantMode: domain.ModelModeOpenAI,
			wantBase: "https://api.example.com/v1",
			wantEnd:  "https://api.example.com/v1/chat/completions",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveModelConfig(tc.request)
			if err != nil {
				t.Fatalf("ResolveModelConfig() error = %v", err)
			}
			if got.Mode != tc.wantMode || got.BaseURL != tc.wantBase || got.Endpoint != tc.wantEnd || got.APIKey != tc.wantKey {
				t.Fatalf("ResolveModelConfig() = %+v", got)
			}
			if tc.wantMode == domain.ModelModeOpenAI {
				wantModel := strings.TrimSpace(tc.request.Model)
				if got.Model != wantModel {
					t.Fatalf("model = %q, want %q", got.Model, wantModel)
				}
			}
		})
	}
}

func TestResolveModelConfigErrors(t *testing.T) {
	cases := []struct {
		name    string
		base    string
		model   string
		apiKey  *string
		message string
	}{
		{"missing model", "https://api.example.com/v1", "  ", nil, errMissingModel},
		{"public http", "http://api.example.com/v1", "m", nil, errHTTPSRequired},
		{"non-http scheme", "ftp://localhost/v1", "m", nil, errHTTPSRequired},
		{"credentials", "https://user:pass@example.com/v1", "m", nil, errInvalidAPIBase},
		{"username only", "https://user@example.com/v1", "m", nil, errInvalidAPIBase},
		{"query", "https://api.example.com/v1?x=1", "m", nil, errInvalidAPIBase},
		{"empty query marker", "https://api.example.com/v1?", "m", nil, errInvalidAPIBase},
		{"fragment", "https://api.example.com/v1#part", "m", nil, errInvalidAPIBase},
		{"relative path", "/v1", "m", nil, errInvalidAPIBase},
		{"missing scheme", "api.example.com/v1", "m", nil, errInvalidAPIBase},
		{"missing host", "https:///v1", "m", nil, errInvalidAPIBase},
		{"port out of range", "https://api.example.com:99999/v1", "m", nil, errInvalidAPIBase},
		{"non-loopback shortened ipv4 over http", "http://3232235777/v1", "m", nil, errHTTPSRequired},
		{"ipv4 leading octet out of range", "https://256.0.0.1/v1", "m", nil, errInvalidAPIBase},
		{"ipv4 address overflow", "https://4294967296/v1", "m", nil, errInvalidAPIBase},
		{"ipv4 too many parts", "https://1.2.3.4.5/v1", "m", nil, errInvalidAPIBase},
		{"newline key", "https://api.example.com/v1", "m", strPtr("sk-\nbad"), errInvalidAPIKey},
		{"carriage return key", "https://api.example.com/v1", "m", strPtr("sk-\rbad"), errInvalidAPIKey},
		{"DEL key", "https://api.example.com/v1", "m", strPtr("sk-\x7fbad"), errInvalidAPIKey},
		{"non latin1 key", "https://api.example.com/v1", "m", strPtr("sk-Ā"), errInvalidAPIKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolveModelConfig(domain.ModelSettingsRequest{
				Mode: domain.ModelModeOpenAI, BaseURL: tc.base, Model: tc.model, APIKey: tc.apiKey,
			})
			if err == nil {
				t.Fatal("ResolveModelConfig() error = nil")
			}
			var configErr *ModelConfigError
			if !errors.As(err, &configErr) {
				t.Fatalf("error type = %T, want *ModelConfigError", err)
			}
			if err.Error() != tc.message {
				t.Fatalf("error = %q, want %q", err.Error(), tc.message)
			}
		})
	}
}

func TestModelSettingsConversion(t *testing.T) {
	cfg, err := ResolveModelConfig(domain.ModelSettingsRequest{
		Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/v1", Model: "m", APIKey: strPtr("secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := ToModelSettingsRequest(cfg)
	if request.Mode != domain.ModelModeOpenAI || request.BaseURL != cfg.BaseURL || request.Model != "m" || request.APIKey == nil || *request.APIKey != "secret" {
		t.Fatalf("ToModelSettingsRequest() = %+v", request)
	}
	public := PublicModelSettings(cfg)
	if !public.HasAPIKey || public.Mode != domain.ModelModeOpenAI || public.BaseURL != cfg.BaseURL || public.Model != "m" {
		t.Fatalf("PublicModelSettings() = %+v", public)
	}

	withoutKey, err := ResolveModelConfig(domain.ModelSettingsRequest{
		Mode: domain.ModelModeOpenAI, BaseURL: "https://api.example.com/v1", Model: "m", APIKey: strPtr("  "),
	})
	if err != nil {
		t.Fatal(err)
	}
	if request := ToModelSettingsRequest(withoutKey); request.APIKey != nil {
		t.Fatalf("blank key should be omitted: %+v", request)
	}
	if PublicModelSettings(withoutKey).HasAPIKey {
		t.Fatal("blank key should report hasApiKey=false")
	}
	mock := PublicModelSettings(ModelConfig{Mode: domain.ModelModeMock})
	if mock.HasAPIKey || mock.Mode != domain.ModelModeMock {
		t.Fatalf("mock public settings = %+v", mock)
	}
}

func TestReadModelConfigFromEnvironment(t *testing.T) {
	for _, key := range []string{"XDER_MODEL_MODE", "XDER_API_BASE", "XDER_MODEL", "XDER_API_KEY"} {
		setTestEnv(t, key, nil)
	}
	cfg, err := ReadModelConfig()
	if err != nil || cfg.Mode != domain.ModelModeMock {
		t.Fatalf("default ReadModelConfig() = %+v, %v", cfg, err)
	}

	setTestEnv(t, "XDER_MODEL_MODE", strPtr("openai"))
	setTestEnv(t, "XDER_API_BASE", strPtr("http://127.0.0.1:11434/v1"))
	setTestEnv(t, "XDER_MODEL", strPtr("local-model"))
	setTestEnv(t, "XDER_API_KEY", strPtr("  secret  "))
	cfg, err = ReadModelConfig()
	if err != nil {
		t.Fatalf("ReadModelConfig() error = %v", err)
	}
	if cfg.Mode != domain.ModelModeOpenAI || cfg.BaseURL != "http://127.0.0.1:11434/v1" ||
		cfg.Endpoint != "http://127.0.0.1:11434/v1/chat/completions" || cfg.Model != "local-model" || cfg.APIKey != "secret" {
		t.Fatalf("ReadModelConfig() = %+v", cfg)
	}

	setTestEnv(t, "XDER_MODEL_MODE", strPtr("other"))
	if _, err := ReadModelConfig(); err == nil || err.Error() != "XDER_MODEL_MODE must be mock or openai" {
		t.Fatalf("invalid mode error = %v", err)
	}
}
