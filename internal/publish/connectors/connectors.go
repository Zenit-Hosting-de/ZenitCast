// Package connectors wires all built-in platform connectors into a registry.
package connectors

import (
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
)

// Options configure the built-in connectors.
type Options struct {
	// HTTP is the shared client; nil selects publish.DefaultHTTP().
	HTTP *publish.HTTP
	// ClientName and Website are used when registering OAuth apps
	// (Mastodon). ClientName defaults to "ZenitCast".
	ClientName string
	Website    string
}

// NewRegistry returns a registry with every built-in connector (discord,
// mastodon).
func NewRegistry(o Options) *publish.Registry {
	return publish.NewRegistry(
		discord.New(discord.Options{HTTP: o.HTTP}),
		mastodon.New(mastodon.Options{HTTP: o.HTTP, ClientName: o.ClientName, Website: o.Website}),
	)
}
