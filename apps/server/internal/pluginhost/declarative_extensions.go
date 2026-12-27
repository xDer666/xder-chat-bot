package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
)

func declarativeRuleMatches(config, required map[string]any) bool {
	for key, expected := range required {
		actual, ok := config[key]
		if !ok || !reflect.DeepEqual(actual, expected) {
			return false
		}
	}
	return true
}

func expandDeclarativeTemplate(template string, config map[string]any, characterID, characterDir, packageDir string) string {
	out := template
	out = strings.ReplaceAll(out, "${character.id}", characterID)
	out = strings.ReplaceAll(out, "${character.dir}", characterDir)
	out = strings.ReplaceAll(out, "${package.dir}", packageDir)
	for key, value := range config {
		out = strings.ReplaceAll(out, "${config."+key+"}", fmt.Sprint(value))
	}
	return out
}

func (d *declarativeRuntime) Diagnostics() any {
	base, ok := d.baseDiagnostics().(map[string]any)
	if !ok || d.pkg.Diagnostics == nil {
		return base
	}
	d.mu.Lock()
	ref := d.diagnosticsTool
	d.mu.Unlock()
	if ref == nil {
		if d.logger != nil {
			d.logger.Warn("plugin.diagnostics_tool_failed", map[string]any{"tool": d.pkg.Diagnostics.Tool, "error": "tool not found"})
		}
		return base
	}
	ttl := time.Duration(d.pkg.Diagnostics.CacheSeconds) * time.Second
	now := time.Now()
	if ttl > 0 {
		d.diagnosticsMu.Lock()
		entry := d.diagnosticsCache
		d.diagnosticsMu.Unlock()
		if entry.valid && now.Before(entry.expiresAt) {
			return mergeDiagnostics(base, entry.value)
		}
	}
	timeout := time.Duration(d.pkg.Diagnostics.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	text, err := d.callPackageTool(ctx, *ref, json.RawMessage(`{}`))
	if err != nil {
		if d.logger != nil {
			d.logger.Warn("plugin.diagnostics_tool_failed", map[string]any{"tool": d.pkg.Diagnostics.Tool, "error": err.Error()})
		}
		return base
	}
	var extra map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &extra); err != nil || extra == nil {
		if d.logger != nil {
			d.logger.Warn("plugin.diagnostics_tool_failed", map[string]any{"tool": d.pkg.Diagnostics.Tool, "error": "result is not a JSON object"})
		}
		return base
	}
	if ttl > 0 {
		d.diagnosticsMu.Lock()
		d.diagnosticsCache = declarativeDiagnosticsCacheEntry{value: extra, expiresAt: now.Add(ttl), valid: true}
		d.diagnosticsMu.Unlock()
	}
	return mergeDiagnostics(base, extra)
}

func mergeDiagnostics(base, extra map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extra))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range extra {
		out[key] = value
	}
	return out
}

func (d *declarativeRuntime) invalidateDiagnosticsCache() {
	d.diagnosticsMu.Lock()
	d.diagnosticsCache = declarativeDiagnosticsCacheEntry{}
	d.diagnosticsMu.Unlock()
}
