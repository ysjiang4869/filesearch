package plugin

// QueryCapabilities describes user-visible query semantics. Optional for existing providers.
type QueryCapabilities struct {
	Regex         bool   `json:"regex"`
	CaseSensitive bool   `json:"case_sensitive"`
	Hint          string `json:"hint"`
}
type QueryCapabilityProvider interface{ QueryCapabilities() QueryCapabilities }

func QuerySupport(p SearchProvider) QueryCapabilities {
	if q, ok := p.(QueryCapabilityProvider); ok {
		return q.QueryCapabilities()
	}
	return QueryCapabilities{Regex: true, CaseSensitive: true, Hint: `多个关键词用空格分开；| 表示任一，-词表示排除`}
}
func SupportsFilter(p SearchProvider, id string) bool {
	for _, supported := range p.SupportedFilterIDs() {
		if supported == id {
			return true
		}
	}
	return false
}
