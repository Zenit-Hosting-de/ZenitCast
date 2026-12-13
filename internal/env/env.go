// Package env loads the infrastructure configuration of ZenitCast from
// environment variables. It is the only configuration source besides the
// database. Every variable can also be given as <NAME>_FILE, which names a
// file whose content is used as the value (Docker and Kubernetes secrets).
package env

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Variable names (ARCHITECTURE section 4.1).
const (
	VarRole                   = "ZENITCAST_ROLE"
	VarRedisURL               = "ZENITCAST_REDIS_URL"
	VarRedisPrefix            = "ZENITCAST_REDIS_PREFIX"
	VarDatabaseURL            = "ZENITCAST_DATABASE_URL"
	VarEncryptionKey          = "ZENITCAST_ENCRYPTION_KEY"
	VarEncryptionKeyOld       = "ZENITCAST_ENCRYPTION_KEY_OLD"
	VarSetupKey               = "ZENITCAST_SETUP_KEY"
	VarPublicURL              = "ZENITCAST_PUBLIC_URL"
	VarListenAddr             = "ZENITCAST_LISTEN_ADDR"
	VarDataDir                = "ZENITCAST_DATA_DIR"
	VarAllowCustomCommands    = "ZENITCAST_ALLOW_CUSTOM_COMMANDS"
	VarLogLevel               = "ZENITCAST_LOG_LEVEL"
	VarLogFormat              = "ZENITCAST_LOG_FORMAT"
	VarGitHubToken            = "ZENITCAST_GITHUB_TOKEN"
	VarTrustedProxies         = "ZENITCAST_TRUSTED_PROXIES"
	VarMetricsAddr            = "ZENITCAST_METRICS_ADDR"
	VarSourcesBlockPrivate    = "ZENITCAST_SOURCES_BLOCK_PRIVATE"
	VarPublishMaxLateness     = "ZENITCAST_PUBLISH_MAX_LATENESS"
	VarMediaInboxDir          = "ZENITCAST_MEDIA_INBOX_DIR"
	VarMediaInboxMaxBytes     = "ZENITCAST_MEDIA_INBOX_MAX_BYTES"
	VarMediaInboxPollInterval = "ZENITCAST_MEDIA_INBOX_POLL_INTERVAL"
	VarElevenLabsAPIKey       = "ZENITCAST_ELEVENLABS_API_KEY"
	VarElevenLabsVoiceID      = "ZENITCAST_ELEVENLABS_VOICE_ID"
	VarGeminiAPIKey           = "GEMINI_API_KEY"
	VarZenitGeminiAPIKey      = "ZENITCAST_GEMINI_API_KEY"

	// FileSuffix is appended to a variable name to read its value from a file.
	FileSuffix = "_FILE"
)

// Defaults for optional variables.
const (
	DefaultRedisPrefix = "zc:"
	DefaultListenAddr  = ":8080"
	DefaultDataDir     = "/data"
	DefaultLogLevel    = "info"
	DefaultLogFormat   = "json"
	// DefaultPublishMaxLateness is used when VarPublishMaxLateness is unset.
	DefaultPublishMaxLateness = 6 * time.Hour
	// DefaultMediaInboxMaxBytes is the default maximum size of a media inbox file (100 MiB).
	DefaultMediaInboxMaxBytes int64 = 100 << 20
	// DefaultMediaInboxPollInterval is how often the watch folder is scanned.
	DefaultMediaInboxPollInterval = 5 * time.Second
)

// KeySize is the required length of an encryption key in bytes.
const KeySize = 32

// Role selects which parts of ZenitCast a process runs.
type Role string

const (
	RoleApp    Role = "app"
	RoleWorker Role = "worker"
	RoleAll    Role = "all"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == RoleApp || r == RoleWorker || r == RoleAll }

// RunsApp reports whether the role includes the web/API/scheduler part.
func (r Role) RunsApp() bool { return r == RoleApp || r == RoleAll }

// RunsWorker reports whether the role includes the LLM worker part.
func (r Role) RunsWorker() bool { return r == RoleWorker || r == RoleAll }

// Config is the typed environment configuration. Secret fields are never
// printed by String or included in errors.
type Config struct {
	Role                Role
	RedisURL            string
	RedisPrefix         string
	DatabaseURL         string
	EncryptionKey       []byte // KeySize bytes, nil when unset
	EncryptionKeyOld    []byte // KeySize bytes, nil when unset
	SetupKey            string
	PublicURL           string // without trailing slash
	ListenAddr          string
	DataDir             string
	AllowCustomCommands bool
	LogLevel            string // debug|info|warn|error
	LogFormat           string // json|text
	// GitHubToken (optional, app role) is sent to the GitHub REST API by
	// the changelog source plugin (higher rate limit, private repos).
	GitHubToken string
	// TrustedProxies (app role) are IP addresses or CIDRs of reverse
	// proxies whose X-Forwarded-For header is used to determine the client
	// IP (rate limits, audit, logs). Empty: no proxy is trusted.
	TrustedProxies []string
	// MetricsAddr, when set, moves /metrics from ListenAddr to a separate
	// listener on this address.
	MetricsAddr string
	// SourcesBlockPrivate (app role) makes source fetches also refuse
	// private ranges (RFC 1918, unique local IPv6, 100.64.0.0/10). Off by
	// default so intranet feeds keep working.
	SourcesBlockPrivate bool
	// PublishMaxLateness (app role) is how late a scheduled post may
	// still go out, e.g. after downtime; later ones fail as missed. 0
	// turns the check off. Default DefaultPublishMaxLateness.
	PublishMaxLateness time.Duration
	// MediaInboxDir (optional, app role) is a local watch folder scanned
	// automatically for rendered media assets (MP4, WebM, PNG, JPG).
	MediaInboxDir string
	// MediaInboxMaxBytes bounds uploaded and watched media files.
	MediaInboxMaxBytes int64
	// MediaInboxPollInterval controls how often MediaInboxDir is polled.
	MediaInboxPollInterval time.Duration
	// ElevenLabsAPIKey (optional, app role) enables automatic voiceover synthesis.
	ElevenLabsAPIKey string
	// ElevenLabsVoiceID (optional, app role) selects the default voice for voiceovers.
	ElevenLabsVoiceID string
	// GeminiAPIKey (optional, app role) authenticates Google Gemini API
	// requests (Imagen 4 & Veo 3.1) when no encrypted key is stored in the
	// Vault. Read from GEMINI_API_KEY (or ZENITCAST_GEMINI_API_KEY) and
	// never logged or printed in plaintext.
	GeminiAPIKey string
}

// Source abstracts the process environment and the file system so tests
// can supply their own values.
type Source struct {
	Lookup   func(name string) (string, bool)
	ReadFile func(path string) ([]byte, error)
}

// OSSource reads the real process environment and file system.
func OSSource() Source { return Source{Lookup: os.LookupEnv, ReadFile: os.ReadFile} }

// MapSource returns a Source backed by a map (files are read from disk).
func MapSource(m map[string]string) Source {
	return Source{
		Lookup:   func(k string) (string, bool) { v, ok := m[k]; return v, ok },
		ReadFile: os.ReadFile,
	}
}

// Load parses the process environment and validates it for the configured
// role.
func Load() (*Config, error) { return LoadFrom(OSSource()) }

// LoadFrom parses src and validates the result for the configured role.
func LoadFrom(src Source) (*Config, error) {
	c, err := Parse(src)
	if err != nil {
		return nil, err
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Parse reads and type-checks all variables but does not check which ones
// are required. Subcommands (migrate, admin) use it together with
// ValidateFor or their own checks.
func Parse(src Source) (*Config, error) {
	if src.Lookup == nil {
		src.Lookup = os.LookupEnv
	}
	if src.ReadFile == nil {
		src.ReadFile = os.ReadFile
	}
	var errs []error
	get := func(name string) string {
		v, err := value(src, name)
		if err != nil {
			errs = append(errs, err)
		}
		return v
	}

	c := &Config{
		Role:              Role(strings.ToLower(get(VarRole))),
		RedisURL:          get(VarRedisURL),
		RedisPrefix:       get(VarRedisPrefix),
		DatabaseURL:       get(VarDatabaseURL),
		SetupKey:          get(VarSetupKey),
		PublicURL:         strings.TrimRight(get(VarPublicURL), "/"),
		ListenAddr:        get(VarListenAddr),
		DataDir:           get(VarDataDir),
		LogLevel:          strings.ToLower(get(VarLogLevel)),
		LogFormat:         strings.ToLower(get(VarLogFormat)),
		GitHubToken:       get(VarGitHubToken),
		MetricsAddr:       get(VarMetricsAddr),
		MediaInboxDir:     get(VarMediaInboxDir),
		ElevenLabsAPIKey:  get(VarElevenLabsAPIKey),
		ElevenLabsVoiceID: get(VarElevenLabsVoiceID),
		GeminiAPIKey:      get(VarGeminiAPIKey),
	}
	if c.GeminiAPIKey == "" {
		c.GeminiAPIKey = get(VarZenitGeminiAPIKey)
	}
	if c.Role == "" {
		c.Role = RoleAll
	}
	if _, ok := lookupAny(src, VarRedisPrefix); !ok {
		c.RedisPrefix = DefaultRedisPrefix
	}
	if c.ListenAddr == "" {
		c.ListenAddr = DefaultListenAddr
	}
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir
	}
	if c.LogLevel == "" {
		c.LogLevel = DefaultLogLevel
	}
	if c.LogFormat == "" {
		c.LogFormat = DefaultLogFormat
	}

	if !c.Role.Valid() {
		errs = append(errs, fmt.Errorf("%s: %q is not one of app, worker, all", VarRole, c.Role))
	}
	if s := get(VarAllowCustomCommands); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %q is not a boolean", VarAllowCustomCommands, s))
		}
		c.AllowCustomCommands = b
	}
	if s := get(VarSourcesBlockPrivate); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %q is not a boolean", VarSourcesBlockPrivate, s))
		}
		c.SourcesBlockPrivate = b
	}
	c.PublishMaxLateness = DefaultPublishMaxLateness
	if s := get(VarPublishMaxLateness); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("%s: %q is not a duration such as 6h (0 turns the check off)", VarPublishMaxLateness, s))
		} else {
			c.PublishMaxLateness = d
		}
	}
	c.MediaInboxMaxBytes = DefaultMediaInboxMaxBytes
	if s := get(VarMediaInboxMaxBytes); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 1<<20 || n > 1<<30 {
			errs = append(errs, fmt.Errorf("%s: %q must be an integer byte count between %d and %d", VarMediaInboxMaxBytes, s, 1<<20, 1<<30))
		} else {
			c.MediaInboxMaxBytes = n
		}
	}
	c.MediaInboxPollInterval = DefaultMediaInboxPollInterval
	if s := get(VarMediaInboxPollInterval); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < 500*time.Millisecond {
			errs = append(errs, fmt.Errorf("%s: %q must be a duration of at least 500ms", VarMediaInboxPollInterval, s))
		} else {
			c.MediaInboxPollInterval = d
		}
	}
	if strings.ContainsAny(c.ElevenLabsAPIKey, " \t\r\n\x00") {
		errs = append(errs, fmt.Errorf("%s: must not contain whitespace", VarElevenLabsAPIKey))
	}
	var err error
	if s := get(VarEncryptionKey); s != "" {
		if c.EncryptionKey, err = ParseKey(s); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", VarEncryptionKey, err))
		}
	}
	if s := get(VarEncryptionKeyOld); s != "" {
		if c.EncryptionKeyOld, err = ParseKey(s); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", VarEncryptionKeyOld, err))
		}
	}
	if c.RedisURL != "" {
		if u, err := url.Parse(c.RedisURL); err != nil || (u.Scheme != "redis" && u.Scheme != "rediss" && u.Scheme != "unix") {
			errs = append(errs, fmt.Errorf("%s: must be a redis://, rediss:// or unix:// URL", VarRedisURL))
		}
	}
	if c.DatabaseURL != "" {
		// The parse error is not included: it quotes the URL and thus the password.
		if u, err := url.Parse(c.DatabaseURL); err != nil {
			errs = append(errs, fmt.Errorf("%s: not a valid URL (characters such as / ? # @ : in the user name or password must be percent-encoded)", VarDatabaseURL))
		} else if u.Scheme != "postgres" && u.Scheme != "postgresql" {
			errs = append(errs, fmt.Errorf("%s: must be a postgres:// or postgresql:// URL", VarDatabaseURL))
		}
	}
	if s := get(VarTrustedProxies); s != "" {
		if c.TrustedProxies, err = ParseProxies(s); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", VarTrustedProxies, err))
		}
	}
	if c.MetricsAddr != "" {
		if _, _, err := net.SplitHostPort(c.MetricsAddr); err != nil {
			errs = append(errs, fmt.Errorf("%s: %q is not a host:port address", VarMetricsAddr, c.MetricsAddr))
		} else if c.MetricsAddr == c.ListenAddr {
			errs = append(errs, fmt.Errorf("%s must differ from %s", VarMetricsAddr, VarListenAddr))
		}
	}
	if strings.ContainsAny(c.GitHubToken, " \t\r\n\x00") {
		errs = append(errs, fmt.Errorf("%s: must not contain whitespace", VarGitHubToken))
	}
	if strings.ContainsAny(c.GeminiAPIKey, " \t\r\n\x00") {
		errs = append(errs, fmt.Errorf("%s: must not contain whitespace", VarGeminiAPIKey))
	}
	if c.PublicURL != "" {
		if u, err := url.Parse(c.PublicURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("%s: must be an absolute http(s) URL", VarPublicURL))
		}
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "warning", "error":
	default:
		errs = append(errs, fmt.Errorf("%s: %q is not one of debug, info, warn, error", VarLogLevel, c.LogLevel))
	}
	switch c.LogFormat {
	case "json", "text":
	default:
		errs = append(errs, fmt.Errorf("%s: %q is not one of json, text", VarLogFormat, c.LogFormat))
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("environment: %w", errors.Join(errs...))
	}
	return c, nil
}

// Validate checks that every variable required by c.Role is set.
func (c *Config) Validate() error { return c.ValidateFor(c.Role) }

// ValidateFor checks that every variable required by role is set.
func (c *Config) ValidateFor(role Role) error {
	var errs []error
	missing := func(name string) { errs = append(errs, fmt.Errorf("%s is required for role %s", name, role)) }
	if !role.Valid() {
		return fmt.Errorf("environment: role %q is invalid", role)
	}
	if c.RedisURL == "" {
		missing(VarRedisURL)
	}
	if role.RunsApp() {
		if c.DatabaseURL == "" {
			missing(VarDatabaseURL)
		}
		if c.EncryptionKey == nil {
			missing(VarEncryptionKey)
		}
		if c.PublicURL == "" {
			missing(VarPublicURL)
		}
	}
	if c.EncryptionKeyOld != nil && c.EncryptionKey != nil && string(c.EncryptionKeyOld) == string(c.EncryptionKey) {
		errs = append(errs, fmt.Errorf("%s must differ from %s", VarEncryptionKeyOld, VarEncryptionKey))
	}
	if len(errs) > 0 {
		return fmt.Errorf("environment: %w", errors.Join(errs...))
	}
	return nil
}

// SecureCookies reports whether the public URL uses HTTPS.
func (c *Config) SecureCookies() bool { return strings.HasPrefix(c.PublicURL, "https://") }

// SlogLevel returns the configured log level.
func (c *Config) SlogLevel() slog.Level {
	switch c.LogLevel {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

// NewLogger builds a slog.Logger writing to w with the configured level and
// format.
func (c *Config) NewLogger(w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: c.SlogLevel()}
	if c.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

// String returns a printable summary with secrets redacted.
func (c *Config) String() string {
	redact := func(set bool) string {
		if set {
			return "<set>"
		}
		return "<unset>"
	}
	return fmt.Sprintf("role=%s redis=%s redisPrefix=%q database=%s encryptionKey=%s encryptionKeyOld=%s setupKey=%s githubToken=%s elevenLabsKey=%s geminiApiKey=%s publicURL=%q listen=%q metrics=%q trustedProxies=%q dataDir=%q mediaInboxDir=%q mediaInboxMaxBytes=%d mediaInboxPoll=%s allowCustomCommands=%t sourcesBlockPrivate=%t publishMaxLateness=%s log=%s/%s",
		c.Role, redact(c.RedisURL != ""), c.RedisPrefix, redact(c.DatabaseURL != ""), redact(c.EncryptionKey != nil),
		redact(c.EncryptionKeyOld != nil), redact(c.SetupKey != ""), redact(c.GitHubToken != ""), redact(c.ElevenLabsAPIKey != ""), redact(c.GeminiAPIKey != ""), c.PublicURL, c.ListenAddr,
		c.MetricsAddr, strings.Join(c.TrustedProxies, ","), c.DataDir, c.MediaInboxDir, c.MediaInboxMaxBytes, c.MediaInboxPollInterval,
		c.AllowCustomCommands, c.SourcesBlockPrivate, c.PublishMaxLateness, c.LogLevel, c.LogFormat)
}

// ParseKey decodes a base64 (standard or URL alphabet, padded or not)
// encryption key and checks that it is KeySize bytes long.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) != KeySize {
				return nil, fmt.Errorf("key must be %d bytes, got %d", KeySize, len(b))
			}
			return b, nil
		}
	}
	return nil, errors.New("key is not valid base64")
}

// ParseProxies splits a comma-separated list of IP addresses and CIDRs
// (e.g. "10.0.0.0/8, 192.168.1.1, fd00::/8") and checks every entry.
// Empty entries are ignored.
func ParseProxies(s string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var err error
		if strings.Contains(p, "/") {
			_, err = netip.ParsePrefix(p)
		} else {
			_, err = netip.ParseAddr(p)
		}
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address or CIDR", p)
		}
		out = append(out, p)
	}
	return out, nil
}

func lookupAny(src Source, name string) (string, bool) {
	if v, ok := src.Lookup(name); ok {
		return v, true
	}
	if v, ok := src.Lookup(name + FileSuffix); ok && v != "" {
		return v, true
	}
	return "", false
}

// value returns the value of name, reading name_FILE when set. Setting both
// is an error. Trailing newlines of file contents are removed.
func value(src Source, name string) (string, error) {
	v, hasValue := src.Lookup(name)
	path, hasFile := src.Lookup(name + FileSuffix)
	if hasFile && path != "" {
		if hasValue && v != "" {
			return "", fmt.Errorf("%s and %s%s are both set", name, name, FileSuffix)
		}
		b, err := src.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("%s%s: %w", name, FileSuffix, err)
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	}
	return strings.TrimSpace(v), nil
}
