package cliutil

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// CliError carries an explicit exit code (1 failed, 3 needs approval, 64 usage).
type CliError struct {
	Exit    int
	Message string
	Hint    string
}

func (e *CliError) Error() string { return e.Message }

const NeedsApprovalHint = "add -y to do it, or run it in a terminal to be asked"

// AgentOptions holds the shared CLI flags for skills, hooks, quiz, conversations.
type AgentOptions struct {
	JSON     bool
	WithText bool
	Yes      bool
	DryRun   bool
	All      bool
	Replace  bool
	Agent    string
	Settings string
	BWLimit  *int
	RSH      map[string]string
	Hosts    map[string]string
	Pack     map[string]string
	Exclude  []string
	Words    []string
}

var badHostRe = regexp.MustCompile(`[\s:'"]`)

// ParseAgentOptions parses standard fluttairbar-cli flags.
func ParseAgentOptions(args []string) (*AgentOptions, error) {
	opts := &AgentOptions{
		RSH:   map[string]string{},
		Hosts: map[string]string{},
		Pack:  map[string]string{},
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		needVal := func() (string, error) {
			if i+1 >= len(args) {
				return "", &CliError{Exit: 64, Message: arg + " needs a value"}
			}
			i++
			return args[i], nil
		}
		needPair := func() (string, string, error) {
			v, err := needVal()
			if err != nil {
				return "", "", err
			}
			at := strings.IndexByte(v, '=')
			if at <= 0 || !PlainName(v[:at]) {
				return "", "", &CliError{Exit: 64, Message: arg + " takes NAME=VALUE"}
			}
			return v[:at], v[at+1:], nil
		}
		switch arg {
		case "--json", "-ojson", "--format=json":
			opts.JSON = true
		case "--format", "-o":
			v, err := needVal()
			if err != nil {
				return nil, err
			}
			if v != "json" && v != "text" {
				return nil, &CliError{Exit: 64, Message: arg + " takes json or text"}
			}
			opts.JSON = v == "json"
		case "--format=text":
			opts.JSON = false
		case "--with-text":
			opts.WithText = true
		case "-y", "--yes":
			opts.Yes = true
		case "-n", "--dry-run":
			opts.DryRun = true
		case "--all":
			opts.All = true
		case "--replace":
			opts.Replace = true
		case "--agent":
			v, err := needVal()
			if err != nil {
				return nil, err
			}
			if !PlainName(v) {
				return nil, &CliError{Exit: 64, Message: fmt.Sprintf("%q is not an agent id", v)}
			}
			opts.Agent = v
		case "--settings":
			v, err := needVal()
			if err != nil {
				return nil, err
			}
			opts.Settings = v
		case "--bwlimit":
			v, err := needVal()
			if err != nil {
				return nil, err
			}
			n, perr := strconv.Atoi(v)
			if perr != nil || n < 0 {
				return nil, &CliError{Exit: 64, Message: "--bwlimit takes KB/s (0 = none)"}
			}
			opts.BWLimit = &n
		case "--rsh":
			k, v, err := needPair()
			if err != nil {
				return nil, err
			}
			opts.RSH[k] = v
		case "--host":
			k, v, err := needPair()
			if err != nil {
				return nil, err
			}
			if v == "" || badHostRe.MatchString(v) {
				return nil, &CliError{Exit: 64, Message: fmt.Sprintf("--host %s takes USER@HOST or HOST", k)}
			}
			opts.Hosts[k] = v
		case "--pack":
			k, v, err := needPair()
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(v) == "" {
				return nil, &CliError{Exit: 64, Message: fmt.Sprintf("--pack %s takes the command that packs there", k)}
			}
			opts.Pack[k] = v
		case "--exclude":
			v, err := needVal()
			if err != nil {
				return nil, err
			}
			opts.Exclude = append(opts.Exclude, v)
		default:
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return nil, &CliError{Exit: 64, Message: "unknown option " + arg}
			}
			opts.Words = append(opts.Words, arg)
		}
	}
	return opts, nil
}

// IsTerminal reports whether f is connected to a character device (TTY).
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// AskFunc prompts a user for yes/no approval.
type AskFunc func(question string) (bool, error)

// Approve enforces fluttairbar-cli's approval contract (-n prints plan & exits 0,
// -y proceeds, TTY asks, non-TTY exits 3).
func Approve(opts *AgentOptions, question string, ask AskFunc, in io.Reader, errOut io.Writer) error {
	if opts.DryRun {
		return &CliError{Exit: 0, Message: ""}
	}
	if opts.Yes {
		return nil
	}
	if ask != nil {
		ok, err := ask(question)
		if err != nil {
			return err
		}
		if !ok {
			return &CliError{Exit: 3, Message: "not done: declined"}
		}
		return nil
	}
	if !IsTerminal(os.Stdin) || !IsTerminal(os.Stderr) {
		return &CliError{Exit: 3, Message: "not done: it needs approval", Hint: NeedsApprovalHint}
	}
	fmt.Fprintf(errOut, "%s [y/N] ", question)
	line, _ := bufio.NewReader(in).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans == "y" || ans == "yes" || ans == "j" || ans == "ja" {
		return nil
	}
	return &CliError{Exit: 3, Message: "not done: declined"}
}

// WriteOutput writes JSON (optionally embedding "text") or plain text.
func WriteOutput(out io.Writer, opts *AgentOptions, data map[string]any, text string) error {
	if !opts.JSON {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		_, err := io.WriteString(out, text)
		return err
	}
	payload := make(map[string]any, len(data)+1)
	for k, v := range data {
		payload[k] = v
	}
	if opts.WithText {
		payload["text"] = text
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(payload)
}

// WriteError emits either structured JSON error (on stdout) or plain stderr text.
func WriteError(out, errOut io.Writer, jsonMode bool, err error) int {
	code := 1
	msg := err.Error()
	hint := ""
	var ce *CliError
	if errors.As(err, &ce) {
		code = ce.Exit
		msg = ce.Message
		hint = ce.Hint
	}
	if code == 0 {
		return 0
	}
	errCode := "failed"
	switch code {
	case 3:
		errCode = "needs-approval"
	case 64:
		errCode = "usage"
	}
	if jsonMode {
		var h any
		if hint != "" {
			h = hint
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{
			"error": map[string]any{
				"code":    errCode,
				"exit":    code,
				"message": msg,
				"hint":    h,
			},
		})
		return code
	}
	fmt.Fprintln(errOut, msg)
	if hint != "" {
		fmt.Fprintln(errOut, hint)
	}
	return code
}
