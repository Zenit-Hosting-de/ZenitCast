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
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/x"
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
	// passed to every connector whose own options leave HTTP unset, and its
	// options (via HTTP.Options()) are propagated to Reddit.HTTP and
	// Meta.HTTPOptions when those fields are completely zero.
	HTTP *publish.HTTP
	// ClientName and Website are used when registering OAuth apps
	// (Mastodon). ClientName defaults to "ZenitCast".
	ClientName string
	Website    string

	Discord  discord.Options
	Bluesky  bluesky.Options
	LinkedIn linkedin.Options
	X        x.Options
	Reddit   reddit.Options
	Meta     meta.Options
}

// NewRegistry returns a registry with every built-in connector: discord,
// mastodon, bluesky, linkedin, x, reddit and meta.
func NewRegistry(o Options) *publish.Registry {
	if o.Discord.HTTP == nil {
		o.Discord.HTTP = o.HTTP
	}
	if o.Bluesky.HTTP == nil {
		o.Bluesky.HTTP = o.HTTP
	}
	if o.LinkedIn.HTTP == nil {
		o.LinkedIn.HTTP = o.HTTP
	}
	if o.X.HTTP == nil {
		o.X.HTTP = o.HTTP
	}
	if o.HTTP != nil {
		sharedOpts := o.HTTP.Options()
		if isZeroHTTPOptions(o.Reddit.HTTP) {
			o.Reddit.HTTP = sharedOpts
		}
		if isZeroHTTPOptions(o.Meta.HTTPOptions) {
			o.Meta.HTTPOptions = sharedOpts
		}
	}
	return publish.NewRegistry(
		discord.New(o.Discord),
		mastodon.New(mastodon.Options{HTTP: o.HTTP, ClientName: o.ClientName, Website: o.Website}),
		bluesky.New(o.Bluesky),
		linkedin.New(o.LinkedIn),
		x.New(o.X),
		reddit.New(o.Reddit),
		meta.New(o.Meta),
	)
}

func isZeroHTTPOptions(h publish.HTTPOptions) bool {
	return h.Timeout == 0 &&
		h.DialTimeout == 0 &&
		h.HeaderTimeout == 0 &&
		h.UserAgent == "" &&
		h.MaxBodyBytes == 0 &&
		h.Now == nil &&
		h.Transport == nil &&
		!h.AllowInternalAddresses
}
