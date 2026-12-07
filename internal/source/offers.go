package source

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TypeOffers is the source type of an offers list: a JSON endpoint the
// operator controls. The endpoint returns an array of offers:
//
//	[
//	  {
//	    "id": "spring-2027",                  // required, stable
//	    "title": "20 % auf alle Webhosting-Tarife", // required
//	    "description": "Nur bis Ende April.",
//	    "url": "https://example.com/angebote/fruehling",
//	    "validFrom": "2027-04-01",            // RFC 3339 or YYYY-MM-DD, optional
//	    "validUntil": "2027-04-30T23:59:59Z", // RFC 3339 or YYYY-MM-DD (inclusive), optional
//	    "price": "4,99 €"                     // string or number, optional
//	  }
//	]
//
// An object {"offers": [...]} is accepted as well. Expired offers are
// skipped; offers that are not valid yet are reported once validFrom is
// reached. Each offer id is reported once.
const TypeOffers = "offers"

const offersSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Angebote (JSON)",
  "description": "JSON-Endpunkt mit einer Liste von Angeboten: [{\"id\", \"title\", \"description\", \"url\", \"validFrom\", \"validUntil\", \"price\"}]. id und title sind Pflicht; Datumsangaben als RFC 3339 oder JJJJ-MM-TT. Abgelaufene Angebote werden übersprungen.",
  "type": "object",
  "required": ["url"],
  "additionalProperties": false,
  "properties": {
    "url": {
      "type": "string",
      "title": "Adresse der Angebotsliste",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "initialItems": {
      "type": "integer",
      "title": "Angebote beim ersten Abruf",
      "description": "Wie viele der neuesten gültigen Angebote beim ersten Abruf übernommen werden.",
      "minimum": 0,
      "maximum": 100,
      "default": 3
    },
    "maxItems": {
      "type": "integer",
      "title": "Höchstens neue Angebote pro Abruf",
      "minimum": 1,
      "maximum": 200,
      "default": 20
    }
  }
}`

// OffersConfig is the config of an offers source.
type OffersConfig struct {
	URL string `json:"url"`
	limits
}

// Offer is one entry of an offers list.
type Offer struct {
	ID          json.RawMessage `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	URL         string          `json:"url,omitempty"`
	ValidFrom   string          `json:"validFrom,omitempty"`
	ValidUntil  string          `json:"validUntil,omitempty"`
	Price       json.RawMessage `json:"price,omitempty"`
}

// Offers reads an operator-controlled offers list.
type Offers struct {
	opts   HTTPOptions
	schema *jsonschema.Schema
}

// NewOffers returns the offers plugin.
func NewOffers(opts HTTPOptions) *Offers {
	return &Offers{opts: opts.withDefaults(), schema: compileSchema(TypeOffers, []byte(offersSchema))}
}

// Type implements SourcePlugin.
func (*Offers) Type() string { return TypeOffers }

// ConfigSchema implements SourcePlugin.
func (o *Offers) ConfigSchema() *jsonschema.Schema { return o.schema }

// ConfigSchemaJSON implements SchemaDocument.
func (*Offers) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(offersSchema) }

// Fetch implements SourcePlugin. It returns the new offers oldest first.
// The offers list is always fetched without conditional headers, because
// offers become valid over time without the document changing.
func (o *Offers) Fetch(ctx context.Context, cfgRaw json.RawMessage, cursorRaw Cursor) ([]ItemDraft, Cursor, error) {
	var cfg OffersConfig
	if err := decodeConfig(o, cfgRaw, &cfg); err != nil {
		return nil, nil, err
	}
	cur := parseSeenCursor(cursorRaw)
	resp, err := o.opts.get(ctx, httpRequest{URL: cfg.URL, Accept: "application/json", Label: "Die Angebotsliste"})
	if err != nil {
		return nil, nil, err
	}
	offers, err := parseOffers(resp.Body)
	if err != nil {
		return nil, nil, &FetchError{Message: "Die Angebotsliste ist kein gültiges JSON im erwarteten Format.", Err: err}
	}
	now := o.opts.Now().UTC()
	var all []ItemDraft
	dup := map[string]bool{}
	for i, of := range offers {
		id := offerID(of.ID)
		title := Truncate(HTMLToText(of.Title), maxTitleRunes)
		if id == "" || title == "" || dup[id] {
			continue
		}
		from, okFrom := parseOfferTime(of.ValidFrom, false)
		until, okUntil := parseOfferTime(of.ValidUntil, true)
		if (of.ValidFrom != "" && !okFrom) || (of.ValidUntil != "" && !okUntil) {
			continue // unparsable dates: skip rather than guess
		}
		if okUntil && !until.After(now) {
			continue // expired
		}
		if okFrom && from.After(now) {
			continue // not valid yet; reported later
		}
		dup[id] = true
		desc := HTMLToText(of.Description)
		raw := map[string]any{"offerId": id, "position": i}
		if okFrom {
			raw["validFrom"] = from.Format(time.RFC3339)
		}
		if okUntil {
			raw["validUntil"] = until.Format(time.RFC3339)
		}
		if p := offerPrice(of.Price); p != "" {
			raw["price"] = p
		}
		var published *time.Time
		if okFrom {
			published = &from
		}
		all = append(all, ItemDraft{
			ExternalID:  Truncate("offer:"+id, 1000),
			Title:       title,
			URL:         resolveLink(cfg.URL, strings.TrimSpace(of.URL)),
			Summary:     Truncate(desc, maxSummaryRunes),
			Content:     Truncate(desc, maxContentRunes),
			PublishedAt: published,
			Raw:         rawJSON(raw),
		})
	}
	sortNewestFirst(all)
	return selectNew(all, cur, cfg.limits, nil, nil)
}

func parseOffers(body []byte) ([]Offer, error) {
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "{") {
		var wrapped struct {
			Offers []Offer `json:"offers"`
		}
		if err := json.Unmarshal(body, &wrapped); err != nil {
			return nil, err
		}
		return wrapped.Offers, nil
	}
	var offers []Offer
	if err := json.Unmarshal(body, &offers); err != nil {
		return nil, err
	}
	return offers, nil
}

// offerID accepts string and number ids.
func offerID(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String()
	}
	return ""
}

// offerPrice accepts string and number prices.
func offerPrice(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return ""
}

// parseOfferTime parses RFC 3339 or a date. A date as end of a range means
// the whole day (until the start of the next day, UTC).
func parseOfferTime(s string, end bool) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		if end {
			t = t.AddDate(0, 0, 1)
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}
