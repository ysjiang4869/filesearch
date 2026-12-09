package plugin

import "context"

// ConfigurablePlugin is an optional interface implemented by SearchProviders that expose
// persistent runtime settings in the unified Settings UI.
type ConfigurablePlugin interface {
	SettingsSchema() []FieldSchema
	GetSettings() map[string]any
	UpdateSettings(ctx context.Context, values map[string]any) error
}
