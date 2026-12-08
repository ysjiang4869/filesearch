package plugin

// WithFilters binds additional reusable filters without changing a provider implementation.
type FilterBinding struct {
	SearchProvider
	Filters []string
}

func WithFilters(p SearchProvider, ids ...string) SearchProvider { return &FilterBinding{p, ids} }
func (p *FilterBinding) SupportedFilterIDs() []string {
	return append(append([]string{}, p.SearchProvider.SupportedFilterIDs()...), p.Filters...)
}
func (p *FilterBinding) QueryCapabilities() QueryCapabilities { return QuerySupport(p.SearchProvider) }
