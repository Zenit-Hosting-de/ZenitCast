package source

import (
	"context"
	"encoding/json"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TypeManual is the source type for ideas entered in the UI.
const TypeManual = "manual"

const manualSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Manuelle Ideen",
  "type": "object"
}`

var manualCompiled = compileSchema(TypeManual, []byte(manualSchema))

// Manual is the plugin of manual sources. It never fetches anything:
// manual ideas are created through the pipeline (POST /api/ideas).
type Manual struct{}

// Type implements SourcePlugin.
func (Manual) Type() string { return TypeManual }

// ConfigSchema implements SourcePlugin.
func (Manual) ConfigSchema() *jsonschema.Schema { return manualCompiled }

// ConfigSchemaJSON implements SchemaDocument.
func (Manual) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(manualSchema) }

// Fetch implements SourcePlugin and returns no items.
func (Manual) Fetch(_ context.Context, _ json.RawMessage, cursor Cursor) ([]ItemDraft, Cursor, error) {
	return nil, cursor, nil
}
