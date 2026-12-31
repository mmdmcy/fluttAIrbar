package quiz

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"fluttairbar/cli/internal/cliutil"
	"fluttairbar/cli/internal/skills"
)

const (
	QuizSchema = "fluttairbar.quiz.v1"
	QuizPrefix = "Answer from your instructions only, without running any command or reading any file, in one short line: "
)

// Question is one quiz prompt with its accepted case-insensitive substrings.
type Question struct {
	Question string
	Accept   []string
}

// AskFunc asks one agent one question and returns its result entry.
type AskFunc func(agent skills.AgentDef, q Question) map[string]any

// ParseQuiz parses quiz.txt (? question, = accepted answer, # comment).
func ParseQuiz(text string) ([]Question, error) {
	var quiz []Question
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for n, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "?"):
			quiz = append(quiz, Question{Question: strings.TrimSpace(line[1:])})
		case strings.HasPrefix(line, "="):
			if len(quiz) == 0 {
				return nil, fmt.Errorf("line %d: an answer before any question", n+1)
			}
			answer := strings.TrimSpace(line[1:])
			q := &quiz[len(quiz)-1]
			if strings.Contains(strings.ToLower(q.Question), strings.ToLower(answer)) {
				return nil, fmt.Errorf("line %d: %q is in its own question, so an echo would pass", n+1, answer)
			}
			q.Accept = append(q.Accept, answer)
		default:
			return nil, fmt.Errorf("line %d: start with ? (question), = (answer) or # (comment)", n+1)
		}
	}
	for _, q := range quiz {
		if q.Question == "" || len(q.Accept) == 0 {
			return nil, fmt.Errorf("question %q has no accepted answer", q.Question)
		}
	}
	if len(quiz) == 0 {
		return nil, errors.New("no questions")
	}
	return quiz, nil
}

// Passes reports whether answer contains any accepted substring (case-insensitive).
func Passes(answer string, accept []string) bool {
	lower := strings.ToLower(answer)
	for _, a := range accept {
		if strings.Contains(lower, strings.ToLower(a)) {
			return true
		}
	}
	return false
}

// AskArgs expands {question} and {out} placeholders in an agent's ask template.
func AskArgs(template []string, question, out string) []string {
	args := make([]string, len(template))
	for i, arg := range template {
		s := strings.ReplaceAll(arg, "{question}", QuizPrefix+question)
		s = strings.ReplaceAll(s, "{out}", out)
		args[i] = s
	}
	return args
}

// QuizFile returns the path to quiz.txt beside the shared instructions file.
func QuizFile(local cliutil.Local, instructions string) string {
	return filepath.Join(filepath.Dir(local.Expand(instructions)), "quiz.txt")
}

// RunQuiz runs quiz.txt against every present agent with an ask command (or only one agent).
func RunQuiz(local cliutil.Local, settings *skills.SkillSettings, only string, ask AskFunc) (map[string]any, error) {
	if settings.Instructions == "" {
		return nil, errors.New(`no shared instructions file: add instructions = "~/PATH/AGENTS.md" to the skills settings (fluttairbar-cli skills settings says where they are)`)
	}
	file := QuizFile(local, settings.Instructions)
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no questions: write %s (? question, = accepted answer)", file)
		}
		return nil, err
	}
	questions, err := ParseQuiz(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	table, err := settings.AgentTable()
	if err != nil {
		return nil, err
	}

	results := []map[string]any{}
	for _, agent := range table {
		if len(agent.Ask) == 0 || (only != "" && agent.ID != only) {
			continue
		}
		parent := filepath.Dir(local.Expand(agent.Dir))
		info, serr := os.Stat(parent)
		if serr != nil || !info.IsDir() {
			continue
		}
		if ask == nil {
			if _, lerr := exec.LookPath(agent.Ask[0]); lerr != nil {
				continue
			}
		}
		fn := ask
		if fn == nil {
			fn = AskOne
		}
		for _, q := range questions {
			results = append(results, fn(agent, q))
		}
	}
	if len(results) == 0 {
		return nil, errors.New("no agent here can be asked (the agent table's ask line)")
	}
	failed := 0
	for _, r := range results {
		if r["passed"] != true {
			failed++
		}
	}
	return map[string]any{
		"schema_version": QuizSchema,
		"questions":      file,
		"results":        results,
		"failed":         failed,
	}, nil
}

// AskOne invokes an agent in a fresh empty temp folder with stdin closed and a 4-minute timeout.
func AskOne(agent skills.AgentDef, q Question) map[string]any {
	result := map[string]any{
		"agent":    agent.ID,
		"question": q.Question,
		"passed":   false,
		"answer":   "",
	}
	dir, err := os.MkdirTemp("", "fluttairbar-quiz-*")
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	defer os.RemoveAll(dir)

	outFile := filepath.Join(dir, "answer.txt")
	args := AskArgs(agent.Ask, q.Question, outFile)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard

	errMsg := ""
	runErr := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		errMsg = "exit status 124"
	} else if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			errMsg = fmt.Sprintf("exit status %d", exitErr.ExitCode())
		} else {
			errMsg = runErr.Error()
		}
	}

	answer := stdout.String()
	hasOut := false
	for _, a := range agent.Ask {
		if a == "{out}" {
			hasOut = true
			break
		}
	}
	if hasOut {
		if fileBytes, rerr := os.ReadFile(outFile); rerr == nil {
			answer = string(fileBytes)
		}
	}
	trimmed := strings.TrimSpace(answer)
	result["answer"] = trimmed
	if errMsg != "" && trimmed == "" {
		result["error"] = errMsg
	}
	result["passed"] = Passes(trimmed, q.Accept)
	return result
}

func firstLine(text string) string {
	line := strings.TrimSpace(text)
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = line[:nl]
	}
	runes := []rune(line)
	if len(runes) > 160 {
		return string(runes[:160]) + "…"
	}
	return line
}

func padRight(s string, width int) string {
	n := len([]rune(s))
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}

// TextQuiz formats a quiz report for human reading.
func TextQuiz(report map[string]any) string {
	results := report["results"].([]map[string]any)
	failed := report["failed"].(int)
	lines := make([]string, 0, len(results)+1)
	for _, r := range results {
		status := "FAIL"
		if r["passed"] == true {
			status = "pass"
		}
		errText := ""
		if e, ok := r["error"]; ok && e != nil {
			errText = fmt.Sprint(e)
		}
		detail := firstLine(fmt.Sprint(r["answer"]) + errText)
		lines = append(lines, fmt.Sprintf("%s %s %v\n      %s", status, padRight(fmt.Sprint(r["agent"]), 8), r["question"], detail))
	}
	lines = append(lines, fmt.Sprintf("%d of %d answered as expected (%v)", len(results)-failed, len(results), report["questions"]))
	return strings.Join(lines, "\n")
}

// Run executes `fluttairbar-cli quiz [--agent ID]` and returns the process exit code.
func Run(args []string, in io.Reader, out, errOut io.Writer) int {
	opts, err := cliutil.ParseAgentOptions(args)
	if err != nil {
		return cliutil.WriteError(out, errOut, wantsJSON(args), err)
	}
	if len(opts.Words) > 0 {
		return cliutil.WriteError(out, errOut, opts.JSON, &cliutil.CliError{
			Exit:    64,
			Message: "usage: fluttairbar-cli quiz [--agent ID]",
		})
	}
	local := cliutil.SystemLocal()
	_, settings, err := skills.LoadSettings(local, opts.Settings, in)
	if err != nil {
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}
	report, err := RunQuiz(local, settings, opts.Agent, nil)
	if err != nil {
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}
	if err := cliutil.WriteOutput(out, opts, report, TextQuiz(report)); err != nil {
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}
	if failed := report["failed"].(int); failed > 0 {
		if !opts.JSON {
			fmt.Fprintf(errOut, "%d answer(s) not as expected: the instructions file is missing something, or an agent does not read it\n", failed)
		}
		return 1
	}
	return 0
}

func wantsJSON(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--json" || arg == "-ojson" || arg == "--format=json" {
			return true
		}
		if (arg == "--format" || arg == "-o") && i+1 < len(args) && args[i+1] == "json" {
			return true
		}
	}
	return false
}
