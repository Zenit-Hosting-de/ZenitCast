// Package defaults embeds the configuration that ships with ZenitCast: JSON
// schemas, adapter presets, prompt templates, default configuration documents
// and examples. Everything here is neutral; Zenit-specific values live only in
// examples/.
package defaults

import "embed"

// FS holds the embedded default files. Paths are relative to this directory,
// e.g. "presets/claude.json" or "schemas/config/llm.schema.json".
//
//go:embed all:schemas all:presets all:prompts all:config all:examples
var FS embed.FS
