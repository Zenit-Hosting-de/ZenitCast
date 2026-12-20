// Command zenitcast is the single ZenitCast binary. Without a subcommand it
// runs the role from ZENITCAST_ROLE (app, worker or all). Subcommands:
//
//	zenitcast [serve]                       run the configured role
//	zenitcast migrate                       apply database migrations and exit
//	zenitcast healthcheck                   GET /healthz on the listen address (Docker HEALTHCHECK)
//	zenitcast admin reset --user <name> [--password-stdin]
//	                                        set a new password for a user (generated and
//	                                        printed once, or read from stdin)
//	zenitcast admin rotate-keys             re-encrypt stored secrets with the current key
//	zenitcast admin check-key               check that the configured keys open the stored secrets
//	zenitcast admin check-context-feed <file|URL|-> [--key-env NAME]
//	                                        check a context feed document against format v1
//	zenitcast version                       print the version
//	zenitcast help                          print the usage
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// Set at build time with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve", "migrate", "healthcheck":
		// These take no arguments: show the help instead of running the
		// command for --help, and refuse anything else rather than
		// ignoring it.
		if len(args) > 0 {
			if isHelpFlag(args[0]) {
				usage(stdout)
				return 0
			}
			fmt.Fprintf(stderr, "zenitcast %s: unexpected argument %q\n\n", cmd, args[0])
			usage(stderr)
			return 2
		}
	}
	var err error
	switch cmd {
	case "serve":
		err = cmdServe()
	case "migrate":
		err = cmdMigrate(stdout)
	case "healthcheck":
		err = cmdHealthcheck(stdout)
	case "admin":
		err = cmdAdmin(args, stdin, stdout)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "zenitcast %s (%s)\n", version, commit)
	case "help", "--help", "-h":
		usage(stdout)
	default:
		fmt.Fprintf(stderr, "zenitcast: unknown command %q\n\n", cmd)
		usage(stderr)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "zenitcast %s: %v\n", cmd, err)
		return 1
	}
	return 0
}

// isHelpFlag reports whether arg asks for help the way the flag package
// understands it.
func isHelpFlag(arg string) bool {
	switch arg {
	case "-h", "-help", "--help":
		return true
	}
	return false
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Usage: zenitcast [command]

Commands:
  serve                     run the role from ZENITCAST_ROLE (default when no command is given)
  migrate                   apply database migrations and exit
  healthcheck               check /healthz on ZENITCAST_LISTEN_ADDR (exit code 0 = healthy)
  admin reset --user NAME   set a new password for NAME and print it
                            (--password-stdin reads the password from stdin)
  admin rotate-keys         re-encrypt all stored secrets and account credentials with
                            ZENITCAST_ENCRYPTION_KEY (needs ZENITCAST_DATABASE_URL and
                            ZENITCAST_ENCRYPTION_KEY_OLD; applies pending migrations first;
                            exit code 1 if any value could not be re-encrypted)
  admin check-key           print the versions of ZENITCAST_ENCRYPTION_KEY(_OLD) and how many
                            stored values use each key version (needs ZENITCAST_DATABASE_URL;
                            exit code 1 if stored values use a key that is not configured)
  admin check-context-feed FILE|URL|- [--key-env NAME]
                            check a context feed document against format v1 and
                            summarize it; --key-env names the environment variable
                            with the access key (sent as Bearer token, HTTPS only);
                            a URL is fetched like a source: loopback, link-local and
                            metadata addresses are always refused, private ranges when
                            ZENITCAST_SOURCES_BLOCK_PRIVATE=true; exit code 1 if invalid
  version                   print the version (also --version, -v)
  help                      print this help (also --help, -h; "COMMAND --help" works too)

Exit codes: 0 success, 1 error, 2 unknown command or unexpected argument.
`)
}

func cmdServe() error {
	cfg, err := env.Load()
	if err != nil {
		return err
	}
	log := cfg.NewLogger(os.Stderr)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	log.Info("starting zenitcast", "version", version, "commit", commit, "role", cfg.Role, "listen", cfg.ListenAddr)
	err = Run(ctx, Options{Config: cfg, Logger: log, Version: version})
	if err != nil {
		log.Error("zenitcast stopped with error", "err", err)
		return err
	}
	log.Info("zenitcast stopped")
	return nil
}

// dbConfig parses the environment and requires a database URL (for the
// subcommands that only touch the database).
func dbConfig() (*env.Config, error) {
	cfg, err := env.Parse(env.OSSource())
	if err != nil {
		return nil, err
	}
	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("%s is required", env.VarDatabaseURL)
	}
	return cfg, nil
}

func cmdMigrate(stdout io.Writer) error {
	cfg, err := dbConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	v, err := st.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "database schema is at version %d\n", v)
	return nil
}

// healthURL turns a listen address into the local /healthz URL.
func healthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q", listen)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

func cmdHealthcheck(stdout io.Writer) error {
	cfg, err := env.Parse(env.OSSource())
	if err != nil {
		return err
	}
	u, err := healthURL(cfg.ListenAddr)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: HTTP %d", resp.StatusCode)
	}
	fmt.Fprintln(stdout, "ok")
	return nil
}

const adminResetUsage = "usage: zenitcast admin reset --user <name> [--password-stdin]"

const adminUsage = "usage: zenitcast admin reset --user <name> [--password-stdin] | zenitcast admin rotate-keys | " +
	"zenitcast admin check-key | zenitcast admin check-context-feed <file|URL|-> [--key-env NAME]"

var adminSubUsage = map[string]string{
	"reset":              adminResetUsage,
	"rotate-keys":        "usage: zenitcast admin rotate-keys",
	"check-key":          "usage: zenitcast admin check-key",
	"check-context-feed": checkContextFeedUsage,
}

// wantsHelp reports whether a help flag appears among the flags of args
// (before a "--" terminator).
func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if isHelpFlag(a) {
			return true
		}
	}
	return false
}

func cmdAdmin(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(adminUsage)
	}
	if isHelpFlag(args[0]) {
		fmt.Fprintln(stdout, adminUsage)
		return nil
	}
	if sub, ok := adminSubUsage[args[0]]; ok && wantsHelp(args[1:]) {
		fmt.Fprintln(stdout, sub)
		return nil
	}
	switch args[0] {
	case "reset":
		return cmdAdminReset(args, stdin, stdout)
	case "rotate-keys":
		if len(args) > 1 {
			return errors.New(adminSubUsage["rotate-keys"])
		}
		return cmdRotateKeys(stdout)
	case "check-key":
		if len(args) > 1 {
			return errors.New(adminSubUsage["check-key"])
		}
		return cmdCheckKey(stdout)
	case "check-context-feed":
		return cmdCheckContextFeed(args[1:], stdin, stdout)
	}
	return errors.New(adminUsage)
}

// cmdRotateKeys re-encrypts every stored secret and account credential
// that is not sealed with ZENITCAST_ENCRYPTION_KEY. The app does the same
// once at every start while ZENITCAST_ENCRYPTION_KEY_OLD is set; the
// command allows to check and finish a rotation before the old key is
// removed.
func cmdRotateKeys(stdout io.Writer) error {
	cfg, err := dbConfig()
	if err != nil {
		return err
	}
	if cfg.EncryptionKey == nil {
		return fmt.Errorf("%s is required", env.VarEncryptionKey)
	}
	if cfg.EncryptionKeyOld == nil {
		return fmt.Errorf("%s is required (the key the values are currently encrypted with)", env.VarEncryptionKeyOld)
	}
	if crypto.EqualBytes(cfg.EncryptionKey, cfg.EncryptionKeyOld) {
		return fmt.Errorf("%s must differ from %s", env.VarEncryptionKeyOld, env.VarEncryptionKey)
	}
	kr, err := crypto.NewKeyring(cfg.EncryptionKey, cfg.EncryptionKeyOld)
	if err != nil {
		return fmt.Errorf("encryption key: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	res, err := web.NewVault(st, kr).RotateKeys(ctx)
	fmt.Fprintf(stdout, "Re-encrypted %d secrets and %d account credentials with the current key (%d failed).\n",
		res.Secrets, res.Accounts, res.Failed)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "All values use the current key; %s can be removed.\n", env.VarEncryptionKeyOld)
	return nil
}

// cmdCheckKey reports whether ZENITCAST_ENCRYPTION_KEY (and
// ZENITCAST_ENCRYPTION_KEY_OLD) can open every stored secret and account
// credential, e.g. after restoring a database dump. It does not migrate
// and changes nothing.
func cmdCheckKey(stdout io.Writer) error {
	cfg, err := dbConfig()
	if err != nil {
		return err
	}
	if cfg.EncryptionKey == nil {
		return fmt.Errorf("%s is required", env.VarEncryptionKey)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	kc, err := checkStoredKeys(ctx, st, cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Current key version (%s): %d\n", env.VarEncryptionKey, kc.Current)
	if kc.Old != 0 {
		fmt.Fprintf(stdout, "Old key version (%s): %d\n", env.VarEncryptionKeyOld, kc.Old)
	} else {
		fmt.Fprintf(stdout, "Old key version (%s): not set\n", env.VarEncryptionKeyOld)
	}
	if len(kc.InUse) == 0 {
		fmt.Fprintln(stdout, "No encrypted values stored yet.")
	}
	for _, v := range store.SortedKeyVersions(kc.InUse) {
		state := keyVersionState(v, kc.Current, kc.Old)
		fmt.Fprintf(stdout, "Stored values with key version %s: %d (%s)\n", v, kc.InUse[v], state)
	}
	if kc.Unknown > 0 {
		return fmt.Errorf("%d stored values use an encryption key that is not configured; "+
			"set the %s the data was encrypted with (see %s)", kc.Unknown, env.VarEncryptionKey, keyMismatchDoc)
	}
	fmt.Fprintln(stdout, "ok: the configured keys open all stored values.")
	return nil
}

func keyVersionState(v string, current, old int) string {
	switch {
	case v == strconv.Itoa(current):
		return "current key"
	case old != 0 && v == strconv.Itoa(old):
		return "old key"
	default:
		return "unknown key"
	}
}

func cmdAdminReset(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("admin reset", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	user := fs.String("user", "", "user name")
	fromStdin := fs.Bool("password-stdin", false, "read the new password from stdin")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("%v (%s)", err, adminResetUsage)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (%s)", fs.Arg(0), adminResetUsage)
	}
	if strings.TrimSpace(*user) == "" {
		return errors.New("--user is required")
	}
	password := ""
	if *fromStdin {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		password = strings.TrimRight(line, "\r\n")
		if password == "" {
			return errors.New("empty password on stdin")
		}
	}
	cfg, err := dbConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	log := cfg.NewLogger(io.Discard)
	svc, err := auth.New(auth.Options{Store: st, Audit: audit.New(st, log), Logger: log})
	if err != nil {
		return err
	}
	set, err := svc.ResetPassword(ctx, *user, password)
	if err != nil {
		if errors.Is(err, auth.ErrNotFound) {
			return fmt.Errorf("user %q not found", *user)
		}
		return err
	}
	if password == "" {
		fmt.Fprintf(stdout, "New password for %s: %s\n", strings.ToLower(strings.TrimSpace(*user)), set)
	} else {
		fmt.Fprintf(stdout, "Password for %s updated.\n", strings.ToLower(strings.TrimSpace(*user)))
	}
	fmt.Fprintln(stdout, "All sessions of the user were ended.")
	return nil
}
