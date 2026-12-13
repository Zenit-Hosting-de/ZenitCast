// Package connectors wires all built-in platform connectors into a registry.
package connectors

import (
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/bluesky"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/linkedin"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/reddit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/tiktok"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/x"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/youtube"
)

// Options configure the built-in connectors.
//
// The per-platform options carry the OAuth client configuration (usually a
// Client func that reads the client id and secret entered in the UI from
// encrypted storage) and refresh callbacks that persist renewed tokens. A zero
// value is valid: the connector is registered, and OAuth flows report a
// missing client configuration until one is supplied.
type Options struct {
	// HTTP is the shared client; nil selects publish.DefaultHTTP(). It is
	// passed to every connector whose own options leave HTTP unset.
	HTTP *publish.HTTP
	// ClientName and Website are used when registering OAuth apps
	// (Mastodon). ClientName defaults to "ZenitCast".
	ClientName string
	Website    string

	Bluesky  bluesky.Options
	LinkedIn linkedin.Options
	X        x.Options
	Reddit   reddit.Options
	Meta     meta.Options
	TikTok   tiktok.Options
	YouTube  youtube.Options
}

// NewRegistry returns a registry with every built-in connector: discord,
// mastodon, bluesky, linkedin, x, reddit, meta, tiktok and youtube.
func NewRegistry(o Options) *publish.Registry {
	if o.Bluesky.HTTP == nil {
		o.Bluesky.HTTP = o.HTTP
	}
	if o.LinkedIn.HTTP == nil {
		o.LinkedIn.HTTP = o.HTTP
	}
	if o.X.HTTP == nil {
		o.X.HTTP = o.HTTP
	}
	if o.TikTok.HTTP == nil {
		o.TikTok.HTTP = o.HTTP
	}
	if o.YouTube.HTTP == nil {
		o.YouTube.HTTP = o.HTTP
	}
	return publish.NewRegistry(
		discord.New(discord.Options{HTTP: o.HTTP}),
		mastodon.New(mastodon.Options{HTTP: o.HTTP, ClientName: o.ClientName, Website: o.Website}),
		bluesky.New(o.Bluesky),
		linkedin.New(o.LinkedIn),
		x.New(o.X),
		reddit.New(o.Reddit),
		meta.New(o.Meta),
		tiktok.New(o.TikTok),
		youtube.New(o.YouTube),
	)
}
