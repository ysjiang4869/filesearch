package filters

import "filesearch/internal/registry"

// RegisterBuiltins registers all built-in FilterPlugins into reg.
// Adding a new filter only requires creating a new file in internal/filters
// and registering it here.
func RegisterBuiltins(reg *registry.Registry, qmSource QuMagieFacetSource) {
	reg.RegisterFilter(&CategoriesFilter{})
	reg.RegisterFilter(&ExtensionsFilter{})
	reg.RegisterFilter(&YearFilter{})
	reg.RegisterFilter(&DateRangeFilter{})
	reg.RegisterFilter(&SizeRangeFilter{})
	reg.RegisterFilter(&ExcludeDirsFilter{})
	reg.RegisterFilter(&MaxDepthFilter{})
	reg.RegisterFilter(&DocYearFilter{})
	reg.RegisterFilter(&MediaTypesFilter{})
	reg.RegisterFilter(&QuMagieFacesFilter{Source: qmSource})
	reg.RegisterFilter(&QuMagieObjectsFilter{Source: qmSource})
	reg.RegisterFilter(&QuMagieCameraFilter{Source: qmSource})
	reg.RegisterFilter(&QuMagieFavoriteFilter{})
	reg.RegisterFilter(&QuMagieOCROnlyFilter{})
}
