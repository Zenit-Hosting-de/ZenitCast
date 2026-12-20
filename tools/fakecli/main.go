// Command fakecli simulates an agent CLI for tests of the llm package. It is
// configured through environment variables (the CLIAdapter injects them
// explicitly, since it clears the environment):
//
//	FAKECLI_MODE         text | claude-json | events | sleep | limit | auth |
//	                     correct | noise | huge | child | echo | fail
//	FAKECLI_OUTPUT       answer text (default "OK")
//	FAKECLI_PROMPT_FILE  if set, every received prompt is appended to this file
//	FAKECLI_STATE        counter file for mode "correct"
//	FAKECLI_SLEEP        sleep duration for "sleep"/"child" (default 60s)
//	FAKECLI_IGNORE_TERM  "1": ignore SIGTERM (forces SIGKILL)
//	FAKECLI_PID_FILE     "child": the child's pid is written here
//	FAKECLI_RESET        "limit": unix epoch appended as "|<epoch>"
//	FAKECLI_LIMIT_IN     "limit": stderr (default) | result | stdout
//	FAKECLI_SIZE         "huge": number of bytes written to stdout
//	FAKECLI_EXIT         exit code for "fail"/"limit"/"auth" (default 1)
//
// The prompt is read from stdin when it is not a pipe-less terminal and no
// "-p <prompt>" argument carries it.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("fakecli 1.2.3")
		return
	}
	mode := env("FAKECLI_MODE", "text")
	if env("FAKECLI_IGNORE_TERM", "") == "1" {
		signal.Ignore(syscall.SIGTERM)
	}
	prompt := readPrompt()
	if f := os.Getenv("FAKECLI_PROMPT_FILE"); f != "" {
		appendFile(f, prompt+"\n<<<END>>>\n")
	}
	out := env("FAKECLI_OUTPUT", "OK")
	exit := 1
	if v, err := strconv.Atoi(os.Getenv("FAKECLI_EXIT")); err == nil {
		exit = v
	}

	switch mode {
	case "text":
		fmt.Print(out)
	case "claude-json":
		printClaude(out, false, "success")
	case "events":
		w := bufio.NewWriter(os.Stdout)
		fmt.Fprintln(w, `{"type":"init","session":"x"}`)
		fmt.Fprintln(w, `{"type":"tool_use","name":"noop"}`)
		r := []rune(out)
		half := len(r) / 2
		writeJSON(w, map[string]any{"type": "text", "text": string(r[:half])})
		writeJSON(w, map[string]any{"type": "text", "text": string(r[half:])})
		fmt.Fprintln(w, `{"type":"status","state":"done"}`)
		w.Flush()
	case "sleep":
		fmt.Fprintln(os.Stderr, "thinking…")
		time.Sleep(sleepDur())
		fmt.Print(out)
	case "limit":
		msg := "Claude AI usage limit reached"
		if r := os.Getenv("FAKECLI_RESET"); r != "" {
			msg += "|" + r
		}
		switch env("FAKECLI_LIMIT_IN", "stderr") {
		case "result":
			printClaude(msg, true, "success")
		case "stdout":
			fmt.Print(msg)
			exit = 0
		default:
			fmt.Fprintln(os.Stderr, msg)
		}
		os.Exit(exit)
	case "auth":
		fmt.Fprintln(os.Stderr, "Invalid API key · Please run /login")
		os.Exit(exit)
	case "fail":
		fmt.Fprintln(os.Stderr, "something broke")
		os.Exit(exit)
	case "correct":
		state := os.Getenv("FAKECLI_STATE")
		n := 0
		if b, err := os.ReadFile(state); err == nil {
			n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		n++
		_ = os.WriteFile(state, []byte(strconv.Itoa(n)), 0o600)
		if n == 1 {
			fmt.Print("Hier ist dein JSON: {\"title\": \"kaputt\", ")
		} else {
			fmt.Print(out)
		}
	case "noise":
		for i := 0; i < 200; i++ {
			fmt.Fprintf(os.Stderr, "warning %d: rate limit nearly reached, not logged in {\"result\":\"stderr\"}\n", i)
		}
		fmt.Print(out)
	case "huge":
		n, _ := strconv.Atoi(env("FAKECLI_SIZE", "10000000"))
		chunk := strings.Repeat("x", 64<<10)
		w := bufio.NewWriter(os.Stdout)
		for n > 0 {
			k := min(n, len(chunk))
			w.WriteString(chunk[:k])
			n -= k
		}
		w.Flush()
	case "child":
		self, _ := os.Executable()
		cmd := exec.Command(self)
		cmd.Env = append(os.Environ(), "FAKECLI_MODE=sleep", "FAKECLI_IGNORE_TERM=1", "FAKECLI_PID_FILE=", "FAKECLI_PROMPT_FILE=")
		cmd.Stdin = strings.NewReader("")
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if f := os.Getenv("FAKECLI_PID_FILE"); f != "" {
			_ = os.WriteFile(f, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
		time.Sleep(sleepDur())
	case "echo":
		wd, _ := os.Getwd()
		entries, _ := os.ReadDir(".")
		perm := ""
		if fi, err := os.Stat("."); err == nil {
			perm = fmt.Sprintf("%o", fi.Mode().Perm())
		}
		writeJSON(os.Stdout, map[string]any{
			"env":     os.Environ(),
			"cwd":     wd,
			"args":    os.Args[1:],
			"prompt":  prompt,
			"entries": len(entries),
			"perm":    perm,
			"pgid":    pgid(),
			"pid":     os.Getpid(),
		})
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", mode)
		os.Exit(2)
	}
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func sleepDur() time.Duration {
	d, err := time.ParseDuration(env("FAKECLI_SLEEP", "60s"))
	if err != nil {
		return time.Minute
	}
	return d
}

func readPrompt() string {
	for i, a := range os.Args[1:] {
		if a == "-p" && i+2 < len(os.Args) && !strings.HasPrefix(os.Args[i+2], "--") {
			return os.Args[i+2]
		}
	}
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		b, _ := io.ReadAll(os.Stdin)
		return string(b)
	}
	return ""
}

func printClaude(result string, isErr bool, subtype string) {
	writeJSON(os.Stdout, map[string]any{
		"type": "result", "subtype": subtype, "is_error": isErr,
		"result": result, "duration_ms": 12, "session_id": "s",
	})
}

func writeJSON(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	w.Write(append(b, '\n'))
}

func appendFile(path, s string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(s)
}
