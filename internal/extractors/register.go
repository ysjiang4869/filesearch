package extractors

import (
	"filesearch/internal/config"
	"filesearch/internal/registry"
)

// RegisterBuiltins registers all built-in and configured external ExtractorPlugins.
func RegisterBuiltins(reg *registry.Registry, cfg *config.Config) {
	reg.RegisterExtractor(&PlainTextExtractor{})
	reg.RegisterExtractor(&OfficeXMLExtractor{})
	reg.RegisterExtractor(NewPDFTextExtractor())
	reg.RegisterExtractor(NewLegacyDocExtractor())
	reg.RegisterExtractor(NewTesseractOCRExtractor(cfg.TesseractLang))

	for _, extCfg := range cfg.ExternalExtractors {
		reg.RegisterExtractor(NewExternalExtractor(extCfg))
	}
}
