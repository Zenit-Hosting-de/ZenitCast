package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TypeStatus is the source type of status pages with an Atlassian
// Statuspage-compatible JSON API (GET <page>/api/v2/incidents.json).
const TypeStatus = "status"

const statusSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Statusseite",
  "description": "Statusseite mit Statuspage-kompatibler JSON-API (/api/v2/incidents.json). Erzeugt Einträge für neue und behobene Störungen.",
  "type": "object",
  "required": ["url"],
  "additionalProperties": false,
  "properties": {
    "url": {
      "type": "string",
      "title": "Adresse der Statusseite",
      "description": "Basisadresse der Statusseite, zum Beispiel https://status.example.com, oder direkt die incidents.json.",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "minImpact": {
      "type": "string",
      "title": "Mindest-Schweregrad",
      "description": "Nur Störungen ab diesem Schweregrad übernehmen.",
      "enum": ["none", "minor", "major", "critical"],
      "default": "none"
    },
    "includeResolved": {
      "type": "boolean",
      "title": "Behobene Störungen melden",
      "description": "Zusätzlich einen Eintrag erzeugen, sobald eine Störung behoben ist.",
      "default": true
    },
    "initialItems": {
      "type": "integer",
      "title": "Einträge beim ersten Abruf",
      "minimum": 0,
      "maximum": 100,
      "default": 3
    },
    "maxItems": {
      "type": "integer",
      "title": "Höchstens neue Einträge pro Abruf",
      "minimum": 1,
      "maximum": 200,
      "default": 20
    }
  }
}`

// StatusConfig is the config of a status source.
type StatusConfig struct {
	URL             string `json:"url"`
	MinImpact       string `json:"minImpact,omitempty"`
	IncludeResolved *bool  `json:"includeResolved,omitempty"`
	limits
}

// Status polls the incidents of a Statuspage-compatible status page.
// Each incident yields an item when it is first seen ("…:new") and, unless
// disabled, when it is resolved ("…:resolved"). An incident that is already
// resolved when first seen yields only the resolved item.
type Status struct {
	opts   HTTPOptions
	schema *jsonschema.Schema
}

// NewStatus returns the status plugin.
func NewStatus(opts HTTPOptions) *Status {
	return &Status{opts: opts.withDefaults(), schema: compileSchema(TypeStatus, []byte(statusSchema))}
}

// Type implements SourcePlugin.
func (*Status) Type() string { return TypeStatus }

// ConfigSchema implements SourcePlugin.
func (s *Status) ConfigSchema() *jsonschema.Schema { return s.schema }

// ConfigSchemaJSON implements SchemaDocument.
func (*Status) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(statusSchema) }

var impactRank = map[string]int{"none": 0, "maintenance": 0, "minor": 1, "major": 2, "critical": 3}

type statusIncident struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Status     string       `json:"status"`
	Impact     string       `json:"impact"`
	Shortlink  string       `json:"shortlink"`
	CreatedAt  optionalTime `json:"created_at"`
	UpdatedAt  optionalTime `json:"updated_at"`
	ResolvedAt optionalTime `json:"resolved_at"`
	Updates    []struct {
		Body      string       `json:"body"`
		Status    string       `json:"status"`
		CreatedAt optionalTime `json:"created_at"`
	} `json:"incident_updates"`
}

type statusIncidents struct {
	Page *struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"page"`
	Incidents []statusIncident `json:"incidents"`
}

// statusEndpoint returns the incidents.json URL of a status page URL.
func statusEndpoint(u string) string {
	u = strings.TrimSpace(u)
	if strings.HasSuffix(strings.SplitN(u, "?", 2)[0], ".json") {
		return u
	}
	return strings.TrimRight(u, "/") + "/api/v2/incidents.json"
}

const maxStatusIncidentIDLen = 200

func statusIncidentKey(id string) (key string, oversized bool) {
	if len(id) <= maxStatusIncidentIDLen {
		return id, false
	}
	sum := sha256.Sum256([]byte(id))
	return "sha256:" + hex.EncodeToString(sum[:]), true
}

// Fetch implements SourcePlugin. It returns the new items oldest first.
func (s *Status) Fetch(ctx context.Context, cfgRaw json.RawMessage, cursorRaw Cursor) ([]ItemDraft, Cursor, error) {
	var cfg StatusConfig
	if err := decodeConfig(s, cfgRaw, &cfg); err != nil {
		return nil, nil, err
	}
	cur := parseSeenCursor(cursorRaw)
	endpoint := statusEndpoint(cfg.URL)
	hreq := httpRequest{URL: endpoint, Accept: "application/json", Label: "Die Statusseite"}
	if cur.Initialized && cur.URL == endpoint {
		hreq.ETag, hreq.LastModified = cur.ETag, cur.LastModified
	}
	resp, err := s.opts.get(ctx, hreq)
	if err != nil {
		return nil, nil, err
	}
	if resp.NotModified {
		return nil, cursorRaw, nil
	}
	var doc statusIncidents
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return nil, nil, &FetchError{Message: "Die Statusseite hat keine gültige Statuspage-API-Antwort geliefert.", Err: err}
	}
	minRank := impactRank[cfg.MinImpact]
	includeResolved := cfg.IncludeResolved == nil || *cfg.IncludeResolved
	pageName, pageURL := "", strings.TrimRight(strings.TrimSuffix(endpoint, "/api/v2/incidents.json"), "/")
	if doc.Page != nil {
		pageName = strings.TrimSpace(doc.Page.Name)
		if doc.Page.URL != "" {
			pageURL = strings.TrimRight(doc.Page.URL, "/")
		}
	}

	var all []ItemDraft
	var extraSeen []string
	dup := map[string]bool{}
	for _, inc := range doc.Incidents {
		id := strings.TrimSpace(inc.ID)
		if id == "" || impactRank[strings.ToLower(inc.Impact)] < minRank {
			continue
		}
		incKey, oversized := statusIncidentKey(id)
		name := Truncate(HTMLToText(inc.Name), maxTitleRunes-12)
		if name == "" {
			name = incKey
		}
		link := resolveLink(endpoint, strings.TrimSpace(inc.Shortlink))
		if link == "" && !oversized {
			link = resolveLink(endpoint, pageURL+"/incidents/"+id)
		}
		raw := map[string]any{"incidentId": incKey, "impact": inc.Impact, "status": inc.Status}
		if pageName != "" {
			raw["page"] = pageName
		}
		resolved := inc.Status == "resolved" || inc.Status == "postmortem"
		newID, resolvedID := "incident:"+incKey+":new", "incident:"+incKey+":resolved"
		if resolved && includeResolved {
			if dup[resolvedID] {
				continue
			}
			dup[resolvedID] = true
			when := firstTime(inc.ResolvedAt.TimePtr(), inc.UpdatedAt.TimePtr(), inc.CreatedAt.TimePtr())
			all = append(all, ItemDraft{
				ExternalID:  resolvedID,
				Title:       "Behoben: " + name,
				URL:         link,
				Summary:     Truncate(latestUpdate(inc), maxSummaryRunes),
				Content:     Truncate(updatesText(inc), maxContentRunes),
				PublishedAt: when,
				Raw:         rawJSON(raw),
			})
			extraSeen = append(extraSeen, newID)
			continue
		}
		if resolved {
			// Not reported; remember the incident so it is not reported as new.
			extraSeen = append(extraSeen, newID)
			continue
		}
		if dup[newID] {
			continue
		}
		dup[newID] = true
		all = append(all, ItemDraft{
			ExternalID:  newID,
			Title:       "Störung: " + name,
			URL:         link,
			Summary:     Truncate(latestUpdate(inc), maxSummaryRunes),
			Content:     Truncate(updatesText(inc), maxContentRunes),
			PublishedAt: firstTime(inc.CreatedAt.TimePtr(), inc.UpdatedAt.TimePtr()),
			Raw:         rawJSON(raw),
		})
	}
	sortNewestFirst(all)
	// An incident seen as new must keep its new id remembered even when it
	// later drops out of the incidents list; selectNew keeps old ids.
	items, cursor, err := selectNew(all, cur, cfg.limits, resp, extraSeen)
	if err != nil {
		return nil, nil, err
	}
	cursor, err = withCursorURL(cursor, endpoint)
	return items, cursor, err
}

func firstTime(ts ...*time.Time) *time.Time {
	for _, t := range ts {
		if t != nil && !t.IsZero() {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

// latestUpdate returns the newest update text of an incident (on equal
// times the first, as Statuspage lists updates newest first).
func latestUpdate(inc statusIncident) string {
	var best string
	var bestAt time.Time
	for _, u := range inc.Updates {
		text := HTMLToText(u.Body)
		if text == "" {
			continue
		}
		at := time.Time{}
		if tp := u.CreatedAt.TimePtr(); tp != nil {
			at = *tp
		}
		if best == "" || at.After(bestAt) {
			best, bestAt = text, at
		}
	}
	return best
}

// updatesText joins all updates of an incident, newest first.
func updatesText(inc statusIncident) string {
	var b strings.Builder
	for _, u := range inc.Updates {
		text := HTMLToText(u.Body)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		if u.Status != "" {
			b.WriteString(u.Status + ": ")
		}
		b.WriteString(text)
	}
	return b.String()
}
