package registry

import (
	"context"
	"sort"
	"strings"
	"sync"

	"filesearch/internal/plugin"
)

// ProviderCapability is the serialized capability descriptor returned by /api/capabilities.
type ProviderCapability struct {
	ID           string                   `json:"id"`
	Name         string                   `json:"name"`
	Description  string                   `json:"description"`
	Order        int                      `json:"order"`
	Health       plugin.ProviderHealth    `json:"health"`
	FilterIDs    []string                 `json:"filter_ids"`
	Sorts        []plugin.SortOption      `json:"sorts"`
	Query        plugin.QueryCapabilities `json:"query"`
	OptionSchema []plugin.FieldSchema     `json:"option_schema,omitempty"`
}

// FilterCapability is the serialized filter descriptor returned by /api/capabilities.
type FilterCapability struct {
	ID                  string               `json:"id"`
	Label               string               `json:"label"`
	Group               string               `json:"group"`
	Order               int                  `json:"order"`
	Stages              []plugin.FilterStage `json:"stages"`
	ApplicableProviders []string             `json:"applicable_providers"`
	Schema              plugin.FieldSchema   `json:"schema"`
	HasDynamicOptions   bool                 `json:"has_dynamic_options"`
}

// ExtractorCapability is the serialized extractor descriptor returned by /api/capabilities.
type ExtractorCapability struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Priority   int      `json:"priority"`
	NeedsOCR   bool     `json:"needs_ocr"`
	Extensions []string `json:"extensions"`
	Available  bool     `json:"available"`
}

// PluginSettingsDescriptor describes persistent settings exposed by a ConfigurablePlugin.
type PluginSettingsDescriptor struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Order       int                  `json:"order"`
	Schema      []plugin.FieldSchema `json:"schema"`
	Values      map[string]any       `json:"values"`
}

// Capabilities aggregates all registered plugins for schema-driven UI rendering.
type Capabilities struct {
	Providers  []ProviderCapability  `json:"providers"`
	Filters    []FilterCapability    `json:"filters"`
	Extractors []ExtractorCapability `json:"extractors"`
}

// Registry stores all SearchProviders, FilterPlugins, ExtractorPlugins, and EnricherPlugins.
type Registry struct {
	mu         sync.RWMutex
	providers  map[string]plugin.SearchProvider
	filters    map[string]plugin.FilterPlugin
	extractors map[string]plugin.ExtractorPlugin
	enrichers  map[string]plugin.EnricherPlugin
}

// New creates an empty Registry.
func New() *Registry {
	return &Registry{
		providers:  make(map[string]plugin.SearchProvider),
		filters:    make(map[string]plugin.FilterPlugin),
		extractors: make(map[string]plugin.ExtractorPlugin),
		enrichers:  make(map[string]plugin.EnricherPlugin),
	}
}

func (r *Registry) RegisterProvider(p plugin.SearchProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.ID()] = p
}

func (r *Registry) RegisterFilter(f plugin.FilterPlugin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filters[f.ID()] = f
}

func (r *Registry) RegisterExtractor(e plugin.ExtractorPlugin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.extractors[e.ID()] = e
}

func (r *Registry) RegisterEnricher(e plugin.EnricherPlugin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enrichers[e.ID()] = e
}

func (r *Registry) Provider(id string) (plugin.SearchProvider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[id]
	return p, ok
}

func (r *Registry) Filter(id string) (plugin.FilterPlugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.filters[id]
	return f, ok
}

func (r *Registry) Providers() []plugin.SearchProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]plugin.SearchProvider, 0, len(r.providers))
	for _, p := range r.providers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order() != out[j].Order() {
			return out[i].Order() < out[j].Order()
		}
		return out[i].ID() < out[j].ID()
	})
	return out
}

func (r *Registry) Filters() []plugin.FilterPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]plugin.FilterPlugin, 0, len(r.filters))
	for _, f := range r.filters {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order() != out[j].Order() {
			return out[i].Order() < out[j].Order()
		}
		return out[i].ID() < out[j].ID()
	})
	return out
}

func (r *Registry) ExtractorsFor(ext string, opts plugin.ExtractOptions) []plugin.ExtractorPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	var out []plugin.ExtractorPlugin
	for _, e := range r.extractors {
		if !e.Available() {
			continue
		}
		if e.CanHandle(ext, opts) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority() != out[j].Priority() {
			return out[i].Priority() > out[j].Priority()
		}
		return out[i].ID() < out[j].ID()
	})
	return out
}

func (r *Registry) Extractors() []plugin.ExtractorPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]plugin.ExtractorPlugin, 0, len(r.extractors))
	for _, e := range r.extractors {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority() != out[j].Priority() {
			return out[i].Priority() > out[j].Priority()
		}
		return out[i].ID() < out[j].ID()
	})
	return out
}

func (r *Registry) Enrichers() []plugin.EnricherPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]plugin.EnricherPlugin, 0, len(r.enrichers))
	for _, e := range r.enrichers {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order() != out[j].Order() {
			return out[i].Order() < out[j].Order()
		}
		return out[i].ID() < out[j].ID()
	})
	return out
}

// FilterAppliesTo reports whether a FilterPlugin applies to a given provider ID.
func FilterAppliesTo(f plugin.FilterPlugin, providerID string) bool {
	for _, s := range f.ApplicableProviders() {
		if s == "*" || s == providerID {
			return true
		}
	}
	return false
}

// Capabilities builds the introspection snapshot consumed by the frontend.
func (r *Registry) Capabilities(ctx context.Context) Capabilities {
	providers := r.Providers()
	filters := r.Filters()
	extractors := r.Extractors()

	caps := Capabilities{
		Providers:  make([]ProviderCapability, 0, len(providers)),
		Filters:    make([]FilterCapability, 0, len(filters)),
		Extractors: make([]ExtractorCapability, 0, len(extractors)),
	}

	for _, p := range providers {
		fids := p.SupportedFilterIDs()
		caps.Providers = append(caps.Providers, ProviderCapability{
			ID:           p.ID(),
			Name:         p.Name(),
			Description:  p.Description(),
			Order:        p.Order(),
			Health:       p.HealthCheck(ctx),
			FilterIDs:    fids,
			Sorts:        p.SupportedSorts(),
			OptionSchema: p.OptionSchema(),
			Query:        plugin.QuerySupport(p),
		})
	}

	for _, f := range filters {
		caps.Filters = append(caps.Filters, FilterCapability{
			ID:                  f.ID(),
			Label:               f.Label(),
			Group:               f.Group(),
			Order:               f.Order(),
			Stages:              f.Stages(),
			ApplicableProviders: f.ApplicableProviders(),
			Schema:              f.Schema(),
			HasDynamicOptions:   f.HasDynamicOptions(),
		})
	}

	for _, e := range extractors {
		caps.Extractors = append(caps.Extractors, ExtractorCapability{
			ID:         e.ID(),
			Name:       e.Name(),
			Priority:   e.Priority(),
			NeedsOCR:   e.NeedsOCR(),
			Extensions: e.Extensions(),
			Available:  e.Available(),
		})
	}

	return caps
}

// PluginSettings collects settings descriptors from all registered providers implementing ConfigurablePlugin.
func (r *Registry) PluginSettings() []PluginSettingsDescriptor {
	providers := r.Providers()
	out := make([]PluginSettingsDescriptor, 0, len(providers))
	for _, p := range providers {
		cp, ok := p.(plugin.ConfigurablePlugin)
		if !ok {
			continue
		}
		out = append(out, PluginSettingsDescriptor{
			ID:          p.ID(),
			Name:        p.Name(),
			Description: p.Description(),
			Order:       p.Order(),
			Schema:      cp.SettingsSchema(),
			Values:      cp.GetSettings(),
		})
	}
	return out
}
