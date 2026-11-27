package ai

import (
	"fmt"

	"boilerplate/internal/platform/config"
)

// NewProviders builds the chat and embedding providers from configuration.
// A provider without credentials is still returned: the app starts, and
// Ready() makes the AI endpoints answer 503 ai_not_configured.
func NewProviders(c config.AIConfig) (chat, embed Provider, err error) {
	var routing *Routing
	if len(c.RouteOrder) > 0 {
		allow := c.RouteAllowFallbacks
		routing = &Routing{Order: c.RouteOrder, AllowFallbacks: &allow}
	}
	switch c.Provider {
	case "mock":
		chat = NewMock()
	case "openai_compat":
		chat = NewOpenAICompat(OpenAIOptions{BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, EmbedModel: c.EmbedModel, Routing: routing})
	case "anthropic":
		chat = NewAnthropic(AnthropicOptions{APIKey: c.AnthropicAPIKey, Model: c.AnthropicModel, BaseURL: c.AnthropicBaseURL})
	default:
		return nil, nil, fmt.Errorf("unknown AI_PROVIDER %q", c.Provider)
	}
	switch c.EmbedProvider {
	case "mock":
		embed = NewMock()
	case "openai_compat":
		embed = NewOpenAICompat(OpenAIOptions{BaseURL: c.EmbedBaseURL, APIKey: c.EmbedAPIKey, Model: c.Model, EmbedModel: c.EmbedModel})
	default:
		return nil, nil, fmt.Errorf("unknown AI_EMBED_PROVIDER %q", c.EmbedProvider)
	}
	return chat, embed, nil
}
