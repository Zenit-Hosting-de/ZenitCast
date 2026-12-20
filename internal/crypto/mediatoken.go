package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

func mediaTokenPayload(assetID, format string, expUnix int64) string {
	return "v1:" + assetID + ":" + format + ":" + strconv.FormatInt(expUnix, 10)
}

func mediaTokenMAC(signKey []byte, payload string) []byte {
	mac := hmac.New(sha256.New, signKey)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// SignMediaToken returns a lowercase hex HMAC-SHA256 signature for a
// short-lived public media URL using the keyring's current domain-separated
// media signing key.
func (k *Keyring) SignMediaToken(assetID, format string, exp time.Time) string {
	if k == nil || len(k.current.mediaSignKey) == 0 || strings.ContainsRune(assetID, ':') || strings.ContainsRune(format, ':') {
		return ""
	}
	payload := mediaTokenPayload(assetID, format, exp.Unix())
	return hex.EncodeToString(mediaTokenMAC(k.current.mediaSignKey, payload))
}

// VerifyMediaToken checks sig against the keyring's current key (and old key
// during rotation) in constant time. It rejects empty inputs, a nil keyring,
// non-lowercase or malformed hex signatures, delimiter characters in assetID
// or format, and expired tokens (expUnix <= now.Unix()).
func (k *Keyring) VerifyMediaToken(assetID, format string, expUnix int64, sig string, now time.Time) bool {
	if k == nil || assetID == "" || format == "" || sig == "" {
		return false
	}
	if strings.ContainsRune(assetID, ':') || strings.ContainsRune(format, ':') {
		return false
	}
	if expUnix <= now.Unix() {
		return false
	}
	if len(sig) != sha256.Size*2 || !isLowerHex(sig) {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	payload := mediaTokenPayload(assetID, format, expUnix)
	ok := len(k.current.mediaSignKey) > 0 && hmac.Equal(got, mediaTokenMAC(k.current.mediaSignKey, payload))
	if k.old != nil && len(k.old.mediaSignKey) > 0 && hmac.Equal(got, mediaTokenMAC(k.old.mediaSignKey, payload)) {
		ok = true
	}
	return ok
}
