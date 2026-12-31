package skills

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"fluttairbar/cli/internal/cliutil"
)

// Run executes `fluttairbar-cli skills ...` and returns the process exit code.
func Run(args []string, in io.Reader, out, errOut io.Writer) int {
	opts, err := cliutil.ParseAgentOptions(args)
	if err != nil {
		return cliutil.WriteError(out, errOut, wantsJSON(args), err)
	}
	if err := run(opts, in, out, errOut); err != nil {
		var ce *cliutil.CliError
		if errors.As(err, &ce) && ce.Exit == 0 {
			return 0
		}
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}
	return 0
}

func run(opts *cliutil.AgentOptions, in io.Reader, out, errOut io.Writer) error {
	local := cliutil.SystemLocal()
	store, settings, err := LoadSettings(local, opts.Settings, in)
	if err != nil {
		return err
	}
	table, err := settings.AgentTable()
	if err != nil {
		return fmt.Errorf("%s: %w", store.Path(), err)
	}
	buildRep := func() map[string]any {
		settingsLabel := store.Path()
		if store.FromStdin() {
			settingsLabel = "-"
		}
		return BuildReport(
			local.Device,
			settings.Collections,
			settings.Off,
			settings.Instructions,
			table,
			ProbeDevice(local, settings.Collections, table, settings.Instructions),
			settingsLabel,
		)
	}

	command := "status"
	var rest []string
	if len(opts.Words) > 0 {
		command = opts.Words[0]
		rest = opts.Words[1:]
	}
	expectWords := func(n int, usage string) error {
		if len(rest) != n {
			return &cliutil.CliError{Exit: 64, Message: "usage: " + usage}
		}
		return nil
	}
	approve := func(question string) error {
		planText := strings.TrimSpace(strings.SplitN(question, "?", 2)[0])
		if opts.DryRun {
			fmt.Fprintf(errOut, "dry run, would: %s\n", planText)
			return &cliutil.CliError{Exit: 0}
		}
		err := cliutil.Approve(opts, question, nil, in, errOut)
		var ce *cliutil.CliError
		if errors.As(err, &ce) && ce.Exit == 3 {
			fmt.Fprintf(errOut, "needs approval: %s\n", planText)
		}
		return err
	}

	switch command {
	case "status":
		if err := expectWords(0, "fluttairbar-cli skills [--format json]"); err != nil {
			return err
		}
		rep := buildRep()
		return cliutil.WriteOutput(out, opts, rep, TextReport(rep))

	case "settings":
		if err := expectWords(0, "fluttairbar-cli skills settings [--format json]"); err != nil {
			return err
		}
		content, err := store.Read()
		if err != nil {
			return err
		}
		pathLabel := store.Path()
		ownLabel := store.Path()
		if store.FromStdin() {
			pathLabel = "-"
			ownLabel = "-"
		}
		text := strings.TrimRight(content, "\n\r\t ")
		if content == "" {
			text = "# no settings yet; they go in " + store.Path()
		}
		data := map[string]any{
			"schema_version": SkillsSchema,
			"path":           pathLabel,
			"exists":         store.Exists(),
			"own":            ownLabel,
			"content":        content,
		}
		return cliutil.WriteOutput(out, opts, data, text)

	case "install":
		plan, err := InstallPlan(local, buildRep(), settings, table, rest, opts.All, opts.Agent, opts.Replace, "")
		if err != nil {
			return err
		}
		if len(plan.Steps) == 0 {
			return cliutil.WriteOutput(out, opts, plan.ToJSON(), TextPlan(plan))
		}
		if !opts.JSON {
			fmt.Fprintln(out, TextPlan(plan))
		}
		if err := approve(plan.Question()); err != nil {
			var ce *cliutil.CliError
			if errors.As(err, &ce) && ce.Exit == 0 && opts.JSON {
				_ = cliutil.WriteOutput(out, opts, plan.ToJSON(), TextPlan(plan))
			}
			return err
		}
		done, err := RunPlan(local, plan)
		if err != nil {
			return err
		}
		return cliutil.WriteOutput(out, opts, done, TextDone(done))

	case "add":
		if err := expectWords(1, "fluttairbar-cli skills add ~/PATH|URL"); err != nil {
			return err
		}
		target, err := ResolveAddTarget(local, rest[0])
		if err != nil {
			return err
		}
		if err := approve(AddQuestion(local.Device, target)); err != nil {
			return err
		}
		added, err := AddCollection(local, store, settings, target)
		if err != nil {
			return err
		}
		return cliutil.WriteOutput(out, opts, added, added["detail"].(string))

	case "remove":
		if err := expectWords(1, "fluttairbar-cli skills remove ~/PATH"); err != nil {
			return err
		}
		q := fmt.Sprintf("Unregister the skill collection %s (its skills and links stay)?", local.Tilde(rest[0]))
		if err := approve(q); err != nil {
			return err
		}
		removed, err := RemoveCollection(local, store, settings, rest[0])
		if err != nil {
			return err
		}
		return cliutil.WriteOutput(out, opts, removed, removed["detail"].(string))

	case "on", "off":
		if err := expectWords(1, "fluttairbar-cli skills "+command+" SKILL [--agent ID]"); err != nil {
			return err
		}
		on := command == "on"
		who := opts.Agent
		if who == "" {
			who = "every agent"
		}
		q := fmt.Sprintf("Switch skill %s off for %s on this device (its link goes, the skill stays)?", rest[0], who)
		if on {
			q = fmt.Sprintf("Switch skill %s on for %s on this device and link it?", rest[0], who)
		}
		if err := approve(q); err != nil {
			return err
		}
		switched, err := SwitchSkill(local, store, settings, buildRep(), rest[0], opts.Agent, on, buildRep)
		if err != nil {
			return err
		}
		return cliutil.WriteOutput(out, opts, switched, strings.Join(switched["lines"].([]string), "\n"))

	default:
		return &cliutil.CliError{
			Exit:    64,
			Message: fmt.Sprintf("unknown skills command %q: status, settings, install, add, remove, on, off", command),
		}
	}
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
