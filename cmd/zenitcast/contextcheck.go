package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
)

const checkContextFeedUsage = "usage: zenitcast admin check-context-feed <file|URL|-> [--key-env NAME]"

// errContextFeedInvalid makes the command exit with 1 after the summary
// already named the problem.
var errContextFeedInvalid = errors.New("context feed is not valid")

// cmdCheckContextFeed checks a context feed document from a file, stdin
// ("-") or a URL with the code the source plugin uses and prints a German
// summary. A URL is fetched like the poller does (SSRF guard,
// ZENITCAST_SOURCES_BLOCK_PRIVATE, size limit, timeout); an access key is
// read from the environment variable named by --key-env, never from the
// command line, and only sent over HTTPS.
func cmdCheckContextFeed(args []string, stdin io.Reader, stdout io.Writer) error {
	blockPrivate := false
	if s := os.Getenv(env.VarSourcesBlockPrivate); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			return fmt.Errorf("%s: %q is not a boolean", env.VarSourcesBlockPrivate, s)
		}
		blockPrivate = b
	}
	source.Version = version
	opts := source.HTTPOptions{HTTPClient: source.NewClient(source.ClientOptions{BlockPrivate: blockPrivate})}
	return checkContextFeed(args, stdin, stdout, opts, time.Now())
}

func checkContextFeed(args []string, stdin io.Reader, stdout io.Writer, opts source.HTTPOptions, now time.Time) error {
	fs := flag.NewFlagSet("admin check-context-feed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	keyEnv := fs.String("key-env", "", "name of the environment variable that holds the access key")
	// Flags may stand before or after the file or URL.
	var target []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return fmt.Errorf("%v (%s)", err, checkContextFeedUsage)
		}
		if fs.NArg() == 0 {
			break
		}
		target = append(target, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(target) != 1 || target[0] == "" {
		return errors.New(checkContextFeedUsage)
	}
	where := target[0]
	isURL := strings.HasPrefix(strings.ToLower(where), "http://") || strings.HasPrefix(strings.ToLower(where), "https://")

	key := ""
	if *keyEnv != "" {
		if !isURL {
			return errors.New("--key-env is only used with a URL")
		}
		key = strings.TrimSpace(os.Getenv(*keyEnv))
		if key == "" {
			return fmt.Errorf("environment variable %s is empty or not set", *keyEnv)
		}
	}

	feed := source.NewContextFeed(opts)
	displayTarget := where
	if isURL {
		if u, err := url.Parse(where); err == nil {
			displayTarget = u.Redacted()
		}
	}
	fmt.Fprintf(stdout, "Kontext-Feed: %s\n", displayTarget)
	var body []byte
	var err error
	switch {
	case isURL:
		ctx, cancel := context.WithTimeout(context.Background(), source.DefaultContextTimeout)
		defer cancel()
		body, err = feed.FetchDocument(ctx, where, key, source.DefaultContextTimeout)
	case where == "-":
		body, err = readLimited(stdin)
	default:
		var f *os.File
		if f, err = os.Open(where); err == nil {
			body, err = readLimited(f)
			f.Close()
		}
	}
	if err != nil {
		fmt.Fprintf(stdout, "Ergebnis: Fehler – %s\n", checkMessage(err))
		return errContextFeedInvalid
	}
	doc, err := feed.ParseDocument(body)
	if err != nil {
		fmt.Fprintf(stdout, "Ergebnis: Fehler – %s\n", checkMessage(err))
		return errContextFeedInvalid
	}
	printContextSummary(stdout, doc, len(body), now)
	return nil
}

// readLimited reads at most the response size limit of a fetch.
func readLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, source.DefaultHTTPMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > source.DefaultHTTPMaxBytes {
		return nil, &source.FetchError{Message: "Der Kontext-Feed ist zu groß."}
	}
	return b, nil
}

// checkMessage returns the UI message of a fetch or parse error.
func checkMessage(err error) string {
	var fe *source.FetchError
	if errors.As(err, &fe) && fe.Message != "" {
		return fe.Message
	}
	return err.Error()
}

// maxListed bounds the listed items and context entries of the summary.
const maxListed = 20

func printContextSummary(w io.Writer, doc *source.ContextFeedDocument, size int, now time.Time) {
	fmt.Fprintf(w, "Ergebnis: OK – das Dokument entspricht dem Format v1 (%d Bytes).\n\n", size)

	fmt.Fprintf(w, "Anlässe (items): %d", len(doc.Items))
	if doc.SkippedItems > 0 {
		fmt.Fprintf(w, ", %d ignoriert (doppelte id oder leerer Titel)", doc.SkippedItems)
	}
	fmt.Fprintln(w)
	for i, it := range doc.Items {
		if i == maxListed {
			fmt.Fprintf(w, "  … und %d weitere\n", len(doc.Items)-maxListed)
			break
		}
		date := "ohne Datum"
		if it.PublishedAt != nil {
			date = it.PublishedAt.Format(time.RFC3339)
		}
		fmt.Fprintf(w, "  - %s  %s  (%s)\n", it.ExternalID, it.Title, date)
	}
	if len(doc.Items) > 0 {
		fmt.Fprintln(w, "  Beim ersten Abruf werden nur die neuesten initialItems (Standard 3) zu Ideen, danach höchstens maxItems neue pro Abruf.")
	}

	var active []pipeline.BackgroundEntry
	expired := 0
	fmt.Fprintf(w, "\nHintergrundwissen (context): %d", len(doc.Context))
	if doc.SkippedContext > 0 {
		fmt.Fprintf(w, ", %d ignoriert (doppelte id)", doc.SkippedContext)
	}
	fmt.Fprintln(w)
	for i, e := range doc.Context {
		state := "gültig"
		if e.ValidUntil != nil {
			state = "gültig bis " + e.ValidUntil.Format(time.RFC3339)
		}
		if e.Active(now) {
			active = append(active, pipeline.BackgroundEntry{Title: e.Title, Text: e.Text, URL: e.URL})
		} else {
			expired++
			state = "abgelaufen seit " + e.ValidUntil.Format(time.RFC3339)
		}
		if i < maxListed {
			fmt.Fprintf(w, "  - %s  %s  (%d Zeichen, %s)\n", e.ID, e.Title, pipeline.BackgroundCost(pipeline.BackgroundEntry{Title: e.Title, Text: e.Text, URL: e.URL}), state)
		} else if i == maxListed {
			fmt.Fprintf(w, "  … und %d weitere\n", len(doc.Context)-maxListed)
		}
	}
	fmt.Fprintf(w, "  aktiv: %d, abgelaufen: %d\n", len(active), expired)

	total := 0
	for _, e := range active {
		total += pipeline.BackgroundCost(e)
	}
	limit := pipeline.DefaultBackgroundLimit
	fmt.Fprintf(w, "\nZeichen für Prompts: %d von höchstens %d (Titel, Text und URL der aktiven Einträge, ohne Quellenname)\n", total, limit)
	if kept, dropped, shortened := pipeline.CapBackground(active, limit); dropped > 0 || shortened {
		fmt.Fprintf(w, "Warnung: Das passt nicht ganz. In den Prompt kämen %d von %d aktiven Einträgen", len(kept), len(active))
		if shortened {
			fmt.Fprint(w, ", der letzte davon gekürzt")
		}
		fmt.Fprintln(w, ". Wichtiges gehört an den Anfang von context.")
	}
	fmt.Fprintln(w, "Hinweis: Die Grenze gilt für alle aktiven Kontext-Feeds zusammen; Quellen mit dem jüngsten Abruf kommen zuerst.")
}
