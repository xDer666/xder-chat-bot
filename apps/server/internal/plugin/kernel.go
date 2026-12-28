// Package plugin is the provider-neutral extension kernel of XDerChatBot.
//
// A native plugin is a compiled, trusted module with a manifest and an explicit
// lifecycle. Plugins contribute through a Context while they are starting; the
// registry publishes immutable snapshots for hot paths such as prompt assembly,
// so ordinary requests never take the registry mutex. Disabling or restarting a
// plugin removes all of its contributions and cancels its owned resources.
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"time"
	"xder-chat-bot/server/internal/domain"
)

// State is the runtime state of a plugin. Enabled is the user's persisted
// preference; State is what actually happened during activation.
type State string

const (
	StateDisabled State = "disabled"
	StateActive   State = "active"
	StateError    State = "error"
)

// Manifest describes a native plugin. DefaultEnabled is used only when the
// user has never saved a preference for the plugin id.
type Manifest struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Description    string   `json:"description"`
	Capabilities   []string `json:"capabilities,omitempty"`
	DefaultEnabled bool     `json:"defaultEnabled"`
}

// Snapshot is safe to serialize to the management UI.
type Snapshot struct {
	Manifest
	Enabled bool   `json:"enabled"`
	State   State  `json:"state"`
	Error   string `json:"error,omitempty"`
}

// Instance is one activation of a native plugin. Start must register its
// contributions through ctx before returning. Stop must release every resource
// it owns (timers, child processes, sockets); registrations are removed by the
// registry automatically.
type Instance interface {
	Start(*Context) error
	Stop(context.Context) error
}

// Factory creates a fresh instance for every activation. The registry never
// reuses an instance after Stop.
type Factory func() Instance

// Definition is the registration record for a compiled-in native plugin.
type Definition struct {
	Manifest Manifest
	Factory  Factory
}

// PromptRequest describes the generation point asking for extra guidance.
// Trigger is "chat" for normal generations and "incoming_call" for the
// read-only call decision turn. MessageType is the stable wire value.
type PromptRequest struct {
	SessionID   string
	Trigger     string
	MessageType string
	ModelName   string
	// VoiceReply marks a turn whose reply shape is already decided upstream
	// (the desktop companion always speaks). Guidance must then describe the
	// body instead of asking the model to choose a shape.
	VoiceReply bool
}

// PromptContribution adds a system instruction at a defined point. Order is
// ascending; the host keeps stable registration order for equal values.
type PromptContribution struct {
	Name  string
	Order int
	Text  string
	// Stable marks text that does not change between turns of the same kind
	// (persona rules, tool instructions, skill listings). The host places it
	// before the conversation so upstream prompt caching can reuse it; unstable
	// text stays right before the current message. Marking a changing text as
	// stable invalidates the cache on every turn.
	Stable bool `json:",omitempty"`
}

// PromptFunc must be fast and side-effect free: it runs on every generation.
type PromptFunc func(PromptRequest) []PromptContribution

// Route is an HTTP contribution below /api/v1. Pattern is a Go regexp matched
// against the path below the API prefix (for example ^/voice/tts$). Named
// capture groups are passed to Handler. BodyLimit overrides the normal parser
// limit when positive. The API host validates Host/Origin and records status
// before dispatching here.
type Route struct {
	Method    string
	Pattern   string
	BodyLimit int64
	Handler   func(http.ResponseWriter, *http.Request, map[string]string) error
}

// FrontendContribution tells the web host which UI capabilities are active.
// The actual code is bundled with the host and keyed by ID; a plugin can never
// inject raw HTML or scripts into the host page.
type FrontendContribution struct {
	ID    string   `json:"id"`
	Slots []string `json:"slots"`
}

// Tool is a model-callable capability contributed by a native plugin or an
// MCP bridge. Handler output is returned to the model and is untrusted data.
type Tool struct {
	Name        string                                                 `json:"name"`
	Title       string                                                 `json:"title,omitempty"`
	Description string                                                 `json:"description"`
	InputSchema json.RawMessage                                        `json:"inputSchema"`
	Source      string                                                 `json:"source,omitempty"`
	Handler     func(context.Context, json.RawMessage) (string, error) `json:"-"`
	// ReplyShape marks a tool whose only job is to choose this turn's reply
	// shape (voice bubble vs text). When the shape is fixed for the turn the
	// host drops these tools: offering one costs a whole extra upstream round.
	ReplyShape bool `json:"-"`
}

// ToolSource is contributed by tool plugins.
type ToolSource interface {
	Tools(context.Context) ([]Tool, error)
}

// BusyReporter lets a plugin refuse disable while a live session is using it.
type BusyReporter interface {
	Busy() bool
}

// ErrBusy is returned when a plugin has active sessions and cannot be stopped.
var ErrBusy = errors.New("plugin is busy")

// Resolver returns the immutable runtime for a character. The platform manager
// implements this; a static resolver keeps legacy single-registry callers working.
type Resolver interface {
	Runtime(characterID string) *Registry
}

type staticResolver struct{ registry *Registry }

func (s staticResolver) Runtime(string) *Registry { return s.registry }

// StaticResolver wraps one registry for the default/legacy scope.
func StaticResolver(registry *Registry) Resolver { return staticResolver{registry: registry} }

type compiledRoute struct {
	method    string
	re        *regexp.Regexp
	bodyLimit int64
	handler   func(http.ResponseWriter, *http.Request, map[string]string) error
}

// RouteMatch is the immutable route description returned to the HTTP host.
type RouteMatch struct {
	BodyLimit int64
	Params    map[string]string
	Handler   func(http.ResponseWriter, *http.Request, map[string]string) error
}

type registration struct {
	prompts      []PromptFunc
	routes       []compiledRoute
	ui           []FrontendContribution
	tools        []Tool
	messageTypes []string
	decorators   []func(*domain.SessionDetail)
	media        *MediaServices
}

type runtime struct {
	prompts      []PromptFunc
	routes       []compiledRoute
	ui           []FrontendContribution
	tools        []Tool
	messageTypes map[string]struct{}
	decorators   []func(*domain.SessionDetail)
	media        *MediaServices
}

type entry struct {
	manifest Manifest
	factory  Factory
	enabled  bool
	state    State
	lastErr  string
	instance Instance
	reg      registration
}

// Registry owns plugin definitions, lifecycle and immutable hot-path snapshots.
type Registry struct {
	mu        sync.Mutex
	dataDir   string
	statePath string
	defs      map[string]*entry
	order     []string
	runtime   atomic.Pointer[runtime]
	closed    bool
	closedCh  chan struct{}
	ctx       context.Context
	cancel    context.CancelFunc
	scope     ScopeOptions
}

// ScopeOptions are supplied by the platform manager to one character runtime.
// Existing global callers leave them zero-valued.
type ScopeOptions struct {
	CharacterID string
	Config      json.RawMessage
	Logger      *Logger
}

// MediaServices are generation-time contributions from one active runtime.
type MediaServices struct {
	Audio    domain.VoiceAudioStorage
	Speakers domain.SpeakerDirectory
}

// ConfigureScope sets immutable per-activation values before Register/Start.
func (r *Registry) ConfigureScope(options ScopeOptions) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.scope = options
	r.mu.Unlock()
}

// NewRegistry creates a registry whose enabled preferences live below dataDir.
func NewRegistry(dataDir string) *Registry {
	ctx, cancel := context.WithCancel(context.Background())
	return &Registry{
		dataDir:   dataDir,
		statePath: filepath.Join(dataDir, "plugins", "state.json"),
		defs:      make(map[string]*entry),
		closedCh:  make(chan struct{}),
		ctx:       ctx,
		cancel:    cancel,
	}
}

// Context is the narrow registration surface handed to one activation.
type Context struct {
	ID          string
	CharacterID string
	DataDir     string
	Config      json.RawMessage
	Logger      *Logger
	registry    *Registry
	reg         registration
}

// AddMediaServices registers the runtime's optional generation media hooks.
func (c *Context) AddMediaServices(audio domain.VoiceAudioStorage, speakers domain.SpeakerDirectory) {
	if c != nil {
		c.reg.media = &MediaServices{Audio: audio, Speakers: speakers}
	}
}

// AddPrompt registers an automatic prompt/context contributor.
func (c *Context) AddPrompt(fn PromptFunc) {
	if c != nil && fn != nil {
		c.reg.prompts = append(c.reg.prompts, fn)
	}
}

// AddMessageType makes a non-core message type valid for generation. Core
// "text" is always available; voice plugins register their own wire values.
func (c *Context) AddMessageType(id string) {
	if c != nil && strings.TrimSpace(id) != "" {
		c.reg.messageTypes = append(c.reg.messageTypes, id)
	}
}

// AddSessionDecorator contributes a read-time transform for session details,
// such as resolving a speaker id to the latest learned display name. It must
// be fast and side-effect free; panics are ignored.
func (c *Context) AddSessionDecorator(fn func(*domain.SessionDetail)) {
	if c != nil && fn != nil {
		c.reg.decorators = append(c.reg.decorators, fn)
	}
}

// AddRoute registers one HTTP endpoint. Invalid patterns make activation fail.
func (c *Context) AddRoute(route Route) error {
	if c == nil {
		return errors.New("plugin context is nil")
	}
	method := strings.ToUpper(strings.TrimSpace(route.Method))
	if method == "" || route.Handler == nil {
		return errors.New("plugin route needs a method and handler")
	}
	pattern := route.Pattern
	if !strings.HasPrefix(pattern, "^") {
		pattern = "^" + pattern
	}
	if !strings.HasSuffix(pattern, "$") {
		pattern += "$"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("compile plugin route %s: %w", route.Pattern, err)
	}
	c.reg.routes = append(c.reg.routes, compiledRoute{method: method, re: re, bodyLimit: route.BodyLimit, handler: route.Handler})
	return nil
}

// AddFrontend declares bundled UI slots owned by this plugin.
func (c *Context) AddFrontend(ui FrontendContribution) {
	if c != nil && strings.TrimSpace(ui.ID) != "" {
		c.reg.ui = append(c.reg.ui, ui)
	}
}

// AddTool registers a model-callable tool. Names are unique among active
// plugins; duplicate names are ignored during snapshot publication.
func (c *Context) AddTool(tool Tool) {
	if c != nil && tool.Handler != nil && validToolName(tool.Name) {
		tool.Source = c.ID
		if len(tool.InputSchema) == 0 {
			tool.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		c.reg.tools = append(c.reg.tools, tool)
	}
}

func validToolName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for index, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
		if !ok || (index == 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

type persistedState struct {
	Enabled map[string]bool `json:"enabled"`
}

func (r *Registry) loadPreferences() map[string]bool {
	data, err := os.ReadFile(r.statePath)
	if err != nil {
		return map[string]bool{}
	}
	var saved persistedState
	if json.Unmarshal(data, &saved) != nil || saved.Enabled == nil {
		return map[string]bool{}
	}
	return saved.Enabled
}

// Register adds a compiled-in plugin definition. It does not start it yet.
func (r *Registry) Register(def Definition) error {
	if err := validateManifest(def.Manifest); err != nil {
		return err
	}
	if def.Factory == nil {
		return errors.New("plugin factory is nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("plugin registry is closed")
	}
	if _, exists := r.defs[def.Manifest.ID]; exists {
		return fmt.Errorf("plugin %q already registered", def.Manifest.ID)
	}
	prefs := r.loadPreferences()
	enabled := def.Manifest.DefaultEnabled
	if value, exists := prefs[def.Manifest.ID]; exists {
		enabled = value
	}
	r.defs[def.Manifest.ID] = &entry{manifest: cloneManifest(def.Manifest), factory: def.Factory, enabled: enabled, state: StateDisabled}
	r.order = append(r.order, def.Manifest.ID)
	r.publishLocked()
	return nil
}

func validateManifest(manifest Manifest) error {
	id := manifest.ID
	if id == "" || strings.TrimSpace(manifest.Name) == "" || strings.TrimSpace(manifest.Version) == "" {
		return errors.New("plugin manifest needs id, name and version")
	}
	for index, r := range id {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_'
		if !ok || (index == 0 && r >= '0' && r <= '9') {
			return fmt.Errorf("invalid plugin id %q", id)
		}
	}
	return nil
}

func cloneManifest(in Manifest) Manifest {
	out := in
	out.Capabilities = append([]string(nil), in.Capabilities...)
	return out
}

// StartEnabled activates every registered plugin whose persisted preference is
// enabled. A failure is recorded on that plugin so other plugins can still run;
// the joined errors are returned for startup diagnostics.
func (r *Registry) StartEnabled(ctx context.Context) error {
	r.mu.Lock()
	ids := append([]string(nil), r.order...)
	r.mu.Unlock()
	var errs []error
	for _, id := range ids {
		r.mu.Lock()
		e := r.defs[id]
		want := e != nil && e.enabled && e.state != StateActive
		r.mu.Unlock()
		if !want {
			continue
		}
		if err := r.activate(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("start plugin %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Registry) activate(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("plugin registry is closed")
	}
	e := r.defs[id]
	if e == nil {
		r.mu.Unlock()
		return fmt.Errorf("unknown plugin %q", id)
	}
	if e.state == StateActive {
		r.mu.Unlock()
		return nil
	}
	factory := e.factory
	r.mu.Unlock()
	instance := factory()
	if instance == nil {
		return errors.New("plugin factory returned nil")
	}
	r.mu.Lock()
	scope := r.scope
	dataDir := r.dataDir
	r.mu.Unlock()
	pctx := &Context{ID: id, CharacterID: scope.CharacterID, DataDir: dataDir, Config: append(json.RawMessage(nil), scope.Config...), Logger: scope.Logger, registry: r}
	startErr := instance.Start(pctx)
	if startErr == nil && ctx.Err() != nil {
		startErr = ctx.Err()
	}
	if startErr != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = instance.Stop(stopCtx)
		cancel()
		r.mu.Lock()
		if e = r.defs[id]; e != nil {
			e.state = StateError
			e.lastErr = startErr.Error()
			e.instance = nil
			e.reg = registration{}
			r.publishLocked()
		}
		r.mu.Unlock()
		return startErr
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = instance.Stop(stopCtx)
		cancel()
		return errors.New("plugin registry closed during activation")
	}
	e = r.defs[id]
	e.instance = instance
	e.reg = pctx.reg
	e.state = StateActive
	e.lastErr = ""
	r.publishLocked()
	r.mu.Unlock()
	return nil
}

func (r *Registry) publishLocked() {
	next := &runtime{messageTypes: make(map[string]struct{})}
	seenTools := make(map[string]struct{})
	for _, id := range r.order {
		e := r.defs[id]
		if e == nil || e.state != StateActive {
			continue
		}
		next.prompts = append(next.prompts, e.reg.prompts...)
		next.routes = append(next.routes, e.reg.routes...)
		next.ui = append(next.ui, e.reg.ui...)
		for _, messageType := range e.reg.messageTypes {
			next.messageTypes[messageType] = struct{}{}
		}
		next.decorators = append(next.decorators, e.reg.decorators...)
		if e.reg.media != nil {
			next.media = e.reg.media
		}
		for _, tool := range e.reg.tools {
			if _, duplicate := seenTools[tool.Name]; duplicate {
				continue
			}
			seenTools[tool.Name] = struct{}{}
			next.tools = append(next.tools, tool)
		}
	}
	r.runtime.Store(next)
}

// Media returns the media hooks contributed by the active runtime.
func (r *Registry) Media() *MediaServices {
	if r == nil {
		return nil
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return nil
	}
	return snapshot.media
}

// DiagnosticsProvider optionally exposes a JSON-safe health/metrics snapshot.
type DiagnosticsProvider interface{ Diagnostics() any }

// PluginDiagnostics asks one active plugin instance for its current health data.
func (r *Registry) PluginDiagnostics(id string) any {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	e := r.defs[id]
	var instance Instance
	if e != nil && e.state == StateActive {
		instance = e.instance
	}
	r.mu.Unlock()
	if provider, ok := instance.(DiagnosticsProvider); ok {
		defer func() { _ = recover() }()
		return provider.Diagnostics()
	}
	return nil
}

// PluginBusy reports whether an active plugin refuses a live lifecycle change.
func (r *Registry) PluginBusy(id string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	e := r.defs[id]
	var instance Instance
	if e != nil && e.state == StateActive {
		instance = e.instance
	}
	r.mu.Unlock()
	if busy, ok := instance.(BusyReporter); ok {
		return busy.Busy()
	}
	return false
}

// DecorateSession applies active read-time contributions to a session detail.
func (r *Registry) DecorateSession(detail *domain.SessionDetail) {
	if r == nil || detail == nil {
		return
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return
	}
	for _, decorate := range snapshot.decorators {
		func() {
			defer func() { _ = recover() }()
			decorate(detail)
		}()
	}
}

// SupportsMessageType reports whether an active plugin registered a non-core
// message type. The core "text" type is always supported by the host itself.
func (r *Registry) SupportsMessageType(id string) bool {
	if id == "text" {
		return true
	}
	if r == nil {
		return false
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return false
	}
	_, ok := snapshot.messageTypes[id]
	return ok
}

// Snapshots returns plugin manifests and runtime states in registration order.
func (r *Registry) Snapshots() []Snapshot {
	if r == nil {
		return []Snapshot{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Snapshot, 0, len(r.order))
	for _, id := range r.order {
		e := r.defs[id]
		out = append(out, Snapshot{Manifest: cloneManifest(e.manifest), Enabled: e.enabled, State: e.state, Error: e.lastErr})
	}
	return out
}

// IsActive reports whether a plugin currently contributes capabilities.
func (r *Registry) IsActive(id string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.defs[id]
	return e != nil && e.state == StateActive
}

// Frontends lists UI contributions of active plugins.
func (r *Registry) Frontends() []FrontendContribution {
	if r == nil {
		return []FrontendContribution{}
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return []FrontendContribution{}
	}
	out := make([]FrontendContribution, len(snapshot.ui))
	copy(out, snapshot.ui)
	return out
}

// EnabledOrder returns active plugin ids in registration order. It is used by
// diagnostics and the management UI without exposing mutable state.
func (r *Registry) EnabledOrder() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.order))
	for _, id := range r.order {
		if r.defs[id].state == StateActive {
			out = append(out, id)
		}
	}
	return out
}

// SetEnabled persists and applies the desired state. Enabling a plugin that
// failed earlier retries activation; activation errors leave the preference
// enabled for a later retry and are returned to the caller.
func (r *Registry) SetEnabled(ctx context.Context, id string, enabled bool) error {
	if r == nil {
		return errors.New("plugin registry is unavailable")
	}
	r.mu.Lock()
	e := r.defs[id]
	if e == nil {
		r.mu.Unlock()
		return fmt.Errorf("unknown plugin %q", id)
	}
	if r.closed {
		r.mu.Unlock()
		return errors.New("plugin registry is closed")
	}
	e.enabled = enabled
	if err := r.persistLocked(); err != nil {
		e.enabled = !enabled
		r.mu.Unlock()
		return err
	}
	if !enabled {
		active := e.state == StateActive
		instance := e.instance
		if active {
			if busy, ok := instance.(BusyReporter); ok && busy.Busy() {
				e.enabled = true
				_ = r.persistLocked()
				r.mu.Unlock()
				return ErrBusy
			}
		}
		r.mu.Unlock()
		if active && instance != nil {
			if err := instance.Stop(ctx); err != nil {
				return err
			}
		}
		r.mu.Lock()
		if e = r.defs[id]; e != nil {
			e.instance = nil
			e.reg = registration{}
			e.state = StateDisabled
			e.lastErr = ""
			r.publishLocked()
		}
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()
	return r.activate(ctx, id)
}

func (r *Registry) persistLocked() error {
	prefs := make(map[string]bool, len(r.defs))
	for id, e := range r.defs {
		prefs[id] = e.enabled
	}
	data, err := json.MarshalIndent(persistedState{Enabled: prefs}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.statePath), 0o700); err != nil {
		return err
	}
	temp := r.statePath + ".tmp"
	if err := os.WriteFile(temp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, r.statePath); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

// Close stops active plugins but preserves their saved enabled preferences.
func (r *Registry) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	close(r.closedCh)
	if r.cancel != nil {
		r.cancel()
	}
	ids := append([]string(nil), r.order...)
	r.mu.Unlock()
	var errs []error
	for index := len(ids) - 1; index >= 0; index-- {
		id := ids[index]
		r.mu.Lock()
		e := r.defs[id]
		var instance Instance
		if e != nil && e.state == StateActive {
			instance = e.instance
		}
		r.mu.Unlock()
		if instance == nil {
			continue
		}
		if err := instance.Stop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("stop plugin %s: %w", id, err))
		}
		r.mu.Lock()
		if e = r.defs[id]; e != nil {
			e.instance = nil
			e.reg = registration{}
			e.state = StateDisabled
		}
		r.publishLocked()
		r.mu.Unlock()
	}
	return errors.Join(errs...)
}

// Closed reports whether Close has begun.
func (r *Registry) Closed() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// PromptSections evaluates active prompt contributors for one generation.
// Each contributor is isolated: a panic or bad plugin cannot block chat.
func (r *Registry) PromptSections(request PromptRequest) []PromptContribution {
	if r == nil {
		return nil
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return nil
	}
	prompts := snapshot.prompts
	if len(prompts) == 0 {
		return nil
	}
	items := make([]PromptContribution, 0, len(prompts))
	for _, fn := range prompts {
		items = append(items, safePrompt(fn, request)...)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Order < items[j].Order })
	return items
}

func safePrompt(fn PromptFunc, request PromptRequest) (out []PromptContribution) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	return fn(request)
}

// MatchRoute finds an active plugin HTTP route. Matching is lock-free after the
// initial snapshot read and returns nil when no plugin owns the path.
func (r *Registry) MatchRoute(method, path string) *RouteMatch {
	if r == nil {
		return nil
	}
	method = strings.ToUpper(method)
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return nil
	}
	for _, route := range snapshot.routes {
		if route.method != method {
			continue
		}
		matches := route.re.FindStringSubmatch(path)
		if matches == nil {
			continue
		}
		params := make(map[string]string)
		for index, name := range route.re.SubexpNames() {
			if index > 0 && name != "" && index < len(matches) {
				params[name] = matches[index]
			}
		}
		return &RouteMatch{BodyLimit: route.bodyLimit, Params: params, Handler: route.handler}
	}
	return nil
}

// Tools returns the immutable active tool list without handlers exposed to JSON.
func (r *Registry) Tools() []Tool {
	if r == nil {
		return []Tool{}
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return []Tool{}
	}
	out := make([]Tool, len(snapshot.tools))
	copy(out, snapshot.tools)
	return out
}

// CallTool executes an active model-callable tool by name.
func (r *Registry) CallTool(ctx context.Context, name string, arguments json.RawMessage) (string, error) {
	if r == nil {
		return "", errors.New("plugin registry is unavailable")
	}
	snapshot := r.runtime.Load()
	if snapshot == nil {
		return "", errors.New("plugin registry is unavailable")
	}
	for _, tool := range snapshot.tools {
		if tool.Name == name {
			return callToolSafely(ctx, tool, arguments)
		}
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func callToolSafely(ctx context.Context, tool Tool, arguments json.RawMessage) (output string, err error) {
	defer func() {
		if recover() != nil {
			output = ""
			err = fmt.Errorf("tool %q failed unexpectedly", tool.Name)
		}
	}()
	return tool.Handler(ctx, arguments)
}
