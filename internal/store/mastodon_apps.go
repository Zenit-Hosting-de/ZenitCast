package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
)

// MastodonAppStore is the PostgreSQL implementation of mastodon.AppStore
// (table mastodon_app). Client secrets are sealed with the keyring; the
// associated data binds each secret to its (instance URL, redirect URI) row,
// so a ciphertext copied to another row does not open. Safe for concurrent
// use when built on a pool-bound Store.
type MastodonAppStore struct {
	st   *Store
	keys *crypto.Keyring
}

var _ mastodon.AppStore = (*MastodonAppStore)(nil)

// MastodonApps returns the Mastodon app store on s. keys must not be nil.
func (s *Store) MastodonApps(keys *crypto.Keyring) *MastodonAppStore {
	return &MastodonAppStore{st: s, keys: keys}
}

func mastodonAppAAD(instanceURL, redirectURI string) []byte {
	return []byte("mastodon_app:" + instanceURL + "\x00" + redirectURI)
}

// GetApp implements mastodon.AppStore. A secret that cannot be opened (e.g.
// sealed with a key that is no longer configured) is reported as an error;
// the connector then registers a new app and overwrites the row.
func (m *MastodonAppStore) GetApp(ctx context.Context, instanceURL, redirectURI string) (mastodon.App, bool, error) {
	var app mastodon.App
	var sealed crypto.Sealed
	err := m.st.db.QueryRow(ctx, `
		SELECT client_id, client_secret_enc, nonce, key_version, scopes
		FROM mastodon_app WHERE instance_url = $1 AND redirect_uri = $2`,
		instanceURL, redirectURI).Scan(&app.ClientID, &sealed.Ciphertext, &sealed.Nonce, &sealed.KeyVersion, &app.Scopes)
	if errors.Is(err, pgx.ErrNoRows) {
		return mastodon.App{}, false, nil
	}
	if err != nil {
		return mastodon.App{}, false, fmt.Errorf("store: load mastodon app: %w", err)
	}
	secret, err := m.keys.OpenString(sealed, mastodonAppAAD(instanceURL, redirectURI))
	if err != nil {
		return mastodon.App{}, false, fmt.Errorf("store: open mastodon app secret: %w", err)
	}
	app.ClientSecret = secret
	return app, true, nil
}

// PutApp implements mastodon.AppStore.
func (m *MastodonAppStore) PutApp(ctx context.Context, instanceURL, redirectURI string, app mastodon.App) error {
	if instanceURL == "" || redirectURI == "" || app.ClientID == "" {
		return errors.New("store: mastodon app needs instance URL, redirect URI and client id")
	}
	sealed, err := m.keys.SealString(app.ClientSecret, mastodonAppAAD(instanceURL, redirectURI))
	if err != nil {
		return fmt.Errorf("store: seal mastodon app secret: %w", err)
	}
	_, err = m.st.db.Exec(ctx, `
		INSERT INTO mastodon_app (instance_url, redirect_uri, client_id, client_secret_enc, nonce, key_version, scopes)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (instance_url, redirect_uri) DO UPDATE SET
			client_id = EXCLUDED.client_id, client_secret_enc = EXCLUDED.client_secret_enc,
			nonce = EXCLUDED.nonce, key_version = EXCLUDED.key_version, scopes = EXCLUDED.scopes,
			updated_at = now()`,
		instanceURL, redirectURI, app.ClientID, sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion, app.Scopes)
	return mapErr(err)
}

// DeleteApp implements mastodon.AppStore; deleting a missing app is not an
// error.
func (m *MastodonAppStore) DeleteApp(ctx context.Context, instanceURL, redirectURI string) error {
	_, err := m.st.db.Exec(ctx, `DELETE FROM mastodon_app WHERE instance_url = $1 AND redirect_uri = $2`,
		instanceURL, redirectURI)
	return mapErr(err)
}

// RotateKeys re-seals every client secret not sealed with the current key
// and returns the number of rewritten rows. Rows whose secret cannot be
// opened are deleted (the connector simply registers the app again) and
// counted in dropped.
func (m *MastodonAppStore) RotateKeys(ctx context.Context) (rotated, dropped int, err error) {
	type row struct {
		instance, redirect string
		sealed             crypto.Sealed
	}
	rows, err := m.st.db.Query(ctx, `
		SELECT instance_url, redirect_uri, client_secret_enc, nonce, key_version
		FROM mastodon_app WHERE key_version <> $1`, m.keys.CurrentVersion())
	if err != nil {
		return 0, 0, err
	}
	list, err := collect(rows, func(r pgx.Row) (*row, error) {
		var x row
		return &x, r.Scan(&x.instance, &x.redirect, &x.sealed.Ciphertext, &x.sealed.Nonce, &x.sealed.KeyVersion)
	})
	if err != nil {
		return 0, 0, err
	}
	for _, x := range list {
		next, changed, err := m.keys.Rotate(x.sealed, mastodonAppAAD(x.instance, x.redirect))
		if err != nil {
			if err := m.DeleteApp(ctx, x.instance, x.redirect); err != nil {
				return rotated, dropped, err
			}
			dropped++
			continue
		}
		if !changed {
			continue
		}
		// Only overwrite the row if it was not replaced concurrently.
		tag, err := m.st.db.Exec(ctx, `
			UPDATE mastodon_app SET client_secret_enc = $3, nonce = $4, key_version = $5, updated_at = now()
			WHERE instance_url = $1 AND redirect_uri = $2 AND key_version = $6 AND nonce = $7`,
			x.instance, x.redirect, next.Ciphertext, next.Nonce, next.KeyVersion, x.sealed.KeyVersion, x.sealed.Nonce)
		if err != nil {
			return rotated, dropped, mapErr(err)
		}
		if tag.RowsAffected() > 0 {
			rotated++
		}
	}
	return rotated, dropped, nil
}
