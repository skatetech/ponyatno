package app

import (
	"boilerplate/internal/modules/assistant"
)

// wireAssistant builds the personal-assistant domain on top of the shared tool
// registry and audit. The Telegram transport and Google/STT integrations are
// wired onto this service in their own steps.
func (a *App) wireAssistant() {
	a.Assistant = assistant.NewService(assistant.NewRepository(a.Pool), a.Audit)
	a.Assistant.SetJobs(a.Jobs)
	a.Assistant.SetGoogle(assistant.NewGoogle(a.Cfg.Google), a.Cfg.TokenEncKey)
	a.Assistant.RegisterJobs(a.Jobs, a.Registry)
	assistant.RegisterTools(a.Tools, a.Assistant)
}
