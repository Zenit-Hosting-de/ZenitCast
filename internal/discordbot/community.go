package discordbot

import (
	"context"
	"strings"
)

const (
	interactionTypeModalSubmit = 5
	responseTypeModal          = 9

	customIDCommunityPrefix       = "zc_community:"
	customIDCommunityVoucher      = "zc_community:voucher:"
	customIDCommunityHelp         = "zc_community:help:"
	customIDCommunityDMFAQ        = "zc_community:dm_faq:"
	customIDCommunityFeedback     = "zc_community:feedback:"
	customIDCommunitySupportModal = "zc_community:modal:support:"

	maxModalTitleRunes   = 45
	maxModalLabelRunes   = 45
	maxModalPlaceholder  = 100
	maxCustomIDLen       = 100
	maxButtonLabelRunes  = 80
	maxButtonsPerRow     = 5
	maxActionRows        = 5
	maxEmbedFields       = 25
	maxEmbedTitleRunes   = 256
	maxEmbedDescRunes    = 4096
	maxEmbedFooterRunes  = 2048
	maxFieldNameRunes    = 256
	maxFieldValueRunes   = 1024
	defaultButtonStyle   = 1
	linkButtonStyle      = 5
	modalTextInputType   = 4
	componentActionRow   = 1
	componentButtonType  = 2
	modalInputStyleShort = 1
	modalInputStylePara  = 2
)

// CommunityActor identifies the Discord user invoking a community interaction.
type CommunityActor struct {
	UserID      string
	Username    string
	DisplayName string
	GuildID     string
	ChannelID   string
	IsDM        bool
}

// CommunityField describes a single Discord embed field in a community reply.
type CommunityField struct {
	Name   string
	Value  string
	Inline bool
}

// CommunityButton describes a Discord button component in a community reply.
type CommunityButton struct {
	Label    string
	CustomID string
	URL      string
	Style    int
}

// CommunityModalInput describes a single text input inside a Discord modal.
type CommunityModalInput struct {
	CustomID    string
	Label       string
	Placeholder string
	Style       int
	Required    bool
	MaxLength   int
}

// CommunityModal describes a Discord modal dialog response (type 9).
type CommunityModal struct {
	CustomID string
	Title    string
	Inputs   []CommunityModalInput
}

// CommunityReply represents a response returned by CommunityProvider methods.
type CommunityReply struct {
	Content     string
	Title       string
	Description string
	Color       string
	Footer      string
	Fields      []CommunityField
	Buttons     []CommunityButton
	Ephemeral   bool
	OpenModal   *CommunityModal
}

// CommunityProvider handles public and community-scoped Discord bot interactions.
type CommunityProvider interface {
	IsCommunityPublic(ctx context.Context) bool
	HandleHelp(ctx context.Context, actor CommunityActor, topic string) (CommunityReply, error)
	HandleVoucher(ctx context.Context, actor CommunityActor, slug string) (CommunityReply, error)
	HandleTariffs(ctx context.Context, actor CommunityActor) (CommunityReply, error)
	HandleFAQDM(ctx context.Context, actor CommunityActor, slug string) (CommunityReply, error)
	HandleSupportSubmit(ctx context.Context, actor CommunityActor, ref, subject, details string) (CommunityReply, error)
}

type interactionResponse struct {
	Type int            `json:"type"`
	Data map[string]any `json:"data,omitempty"`
}

// DefaultSupportModal returns the canonical support & feedback modal dialog for the given ref.
func DefaultSupportModal(ref string) *CommunityModal {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "command"
	}
	maxRefLen := maxCustomIDLen - len(customIDCommunitySupportModal)
	if len(ref) > maxRefLen {
		ref = truncateRunes(ref, maxRefLen)
	}
	return &CommunityModal{
		CustomID: customIDCommunitySupportModal + ref,
		Title:    "Support & Feedback",
		Inputs: []CommunityModalInput{
			{
				CustomID:    "subject",
				Label:       "Betreff",
				Placeholder: "Kurze Zusammenfassung deines Anliegens",
				Style:       modalInputStyleShort,
				Required:    true,
				MaxLength:   100,
			},
			{
				CustomID:    "details",
				Label:       "Beschreibung",
				Placeholder: "Beschreibe dein Anliegen oder Feedback möglichst genau",
				Style:       modalInputStylePara,
				Required:    true,
				MaxLength:   1000,
			},
		},
	}
}

func communityReplyToResponse(reply CommunityReply) interactionResponse {
	if reply.OpenModal != nil {
		return interactionResponse{
			Type: responseTypeModal,
			Data: buildCommunityModalData(reply.OpenModal),
		}
	}

	data := map[string]any{
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	if reply.Ephemeral {
		data["flags"] = responseFlagEphemeral
	}
	if strings.TrimSpace(reply.Content) != "" {
		data["content"] = reply.Content
	}

	if hasCommunityEmbed(reply) {
		embed := map[string]any{
			"color": parseEmbedColor(reply.Color),
		}
		if title := strings.TrimSpace(reply.Title); title != "" {
			embed["title"] = truncateRunes(title, maxEmbedTitleRunes)
		}
		if desc := strings.TrimSpace(reply.Description); desc != "" {
			embed["description"] = truncateRunes(desc, maxEmbedDescRunes)
		}
		if len(reply.Fields) > 0 {
			fields := make([]map[string]any, 0, min(len(reply.Fields), maxEmbedFields))
			for _, f := range reply.Fields {
				if len(fields) >= maxEmbedFields {
					break
				}
				name := strings.TrimSpace(f.Name)
				value := strings.TrimSpace(f.Value)
				if name == "" || value == "" {
					continue
				}
				fields = append(fields, map[string]any{
					"name":   truncateRunes(name, maxFieldNameRunes),
					"value":  truncateRunes(value, maxFieldValueRunes),
					"inline": f.Inline,
				})
			}
			if len(fields) > 0 {
				embed["fields"] = fields
			}
		}
		if footer := strings.TrimSpace(reply.Footer); footer != "" {
			embed["footer"] = map[string]string{
				"text": truncateRunes(footer, maxEmbedFooterRunes),
			}
		}
		data["embeds"] = []map[string]any{embed}
	}

	if rows := buildCommunityButtonRows(reply.Buttons); len(rows) > 0 {
		data["components"] = rows
	}

	return interactionResponse{
		Type: responseTypeChannelMessage,
		Data: data,
	}
}

func hasCommunityEmbed(reply CommunityReply) bool {
	return strings.TrimSpace(reply.Title) != "" ||
		strings.TrimSpace(reply.Description) != "" ||
		len(reply.Fields) > 0 ||
		strings.TrimSpace(reply.Footer) != ""
}

func buildCommunityModalData(modal *CommunityModal) map[string]any {
	rows := make([]map[string]any, 0, min(len(modal.Inputs), maxActionRows))
	for _, input := range modal.Inputs {
		if len(rows) >= maxActionRows {
			break
		}
		cid := strings.TrimSpace(input.CustomID)
		label := strings.TrimSpace(input.Label)
		if cid == "" || label == "" {
			continue
		}
		style := input.Style
		if style != modalInputStyleShort && style != modalInputStylePara {
			style = modalInputStyleShort
		}
		comp := map[string]any{
			"type":      modalTextInputType,
			"custom_id": truncateRunes(cid, maxCustomIDLen),
			"label":     truncateRunes(label, maxModalLabelRunes),
			"style":     style,
			"required":  input.Required,
		}
		if ph := strings.TrimSpace(input.Placeholder); ph != "" {
			comp["placeholder"] = truncateRunes(ph, maxModalPlaceholder)
		}
		if input.MaxLength > 0 {
			comp["max_length"] = min(input.MaxLength, 4000)
		}
		rows = append(rows, map[string]any{
			"type":       componentActionRow,
			"components": []map[string]any{comp},
		})
	}

	return map[string]any{
		"custom_id":  truncateRunes(strings.TrimSpace(modal.CustomID), maxCustomIDLen),
		"title":      truncateRunes(strings.TrimSpace(modal.Title), maxModalTitleRunes),
		"components": rows,
	}
}

func buildCommunityButtonRows(buttons []CommunityButton) []map[string]any {
	if len(buttons) == 0 {
		return nil
	}
	valid := make([]map[string]any, 0, len(buttons))
	for _, btn := range buttons {
		if len(valid) >= maxButtonsPerRow*maxActionRows {
			break
		}
		label := truncateRunes(strings.TrimSpace(btn.Label), maxButtonLabelRunes)
		if label == "" {
			continue
		}
		rawURL := strings.TrimSpace(btn.URL)
		if rawURL != "" {
			if !isValidHTTPURL(rawURL) {
				continue
			}
			valid = append(valid, map[string]any{
				"type":  componentButtonType,
				"style": linkButtonStyle,
				"label": label,
				"url":   rawURL,
			})
			continue
		}
		cid := strings.TrimSpace(btn.CustomID)
		if cid == "" || len(cid) > maxCustomIDLen {
			continue
		}
		style := btn.Style
		if style < 1 || style > 4 {
			style = defaultButtonStyle
		}
		valid = append(valid, map[string]any{
			"type":      componentButtonType,
			"style":     style,
			"label":     label,
			"custom_id": cid,
		})
	}
	if len(valid) == 0 {
		return nil
	}

	rows := make([]map[string]any, 0, (len(valid)+maxButtonsPerRow-1)/maxButtonsPerRow)
	for i := 0; i < len(valid); i += maxButtonsPerRow {
		end := min(i+maxButtonsPerRow, len(valid))
		rows = append(rows, map[string]any{
			"type":       componentActionRow,
			"components": valid[i:end],
		})
	}
	return rows
}
