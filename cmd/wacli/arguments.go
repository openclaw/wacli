package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// checkArguments returns a help target or an error before Cobra can dispatch.
// Shell completions describe a partial command line, including a final empty word.
func checkArguments(root *cobra.Command, args []string) (*cobra.Command, error) {
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		return nil, nil
	}
	options := args
	if end := slices.Index(args, "--"); end >= 0 {
		options = args[:end]
	}
	if slices.Contains(options, "--help") || slices.Contains(options, "-h") {
		return helpTarget(root, options), nil
	}

	cmd, rest, _ := root.Find(args)
	cmd.InitDefaultHelpFlag()
	cmd.InitDefaultVersionFlag()
	if err := validateArguments(cmd, rest); err != nil {
		// Don't let pflag consume an output switch as the missing value.
		for _, arg := range options {
			name, _, _ := strings.Cut(arg, "=")
			if name == "--json" || name == "--events" {
				_ = root.PersistentFlags().Parse([]string{arg})
			}
		}
		return nil, err
	}
	return nil, nil
}

func helpTarget(root *cobra.Command, args []string) *cobra.Command {
	// A flag before its subcommand can be a switch on one command and take
	// a value on another (--community). Match paths using their own flags.
	var commands []*cobra.Command
	values := make(map[string]bool)
	var collect func(*cobra.Command)
	collect = func(cmd *cobra.Command) {
		commands = append(commands, cmd)
		cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if f.NoOptDefVal == "" {
				values["--"+f.Name] = true
				if f.Shorthand != "" {
					values["-"+f.Shorthand] = true
				}
			}
		})
		for _, child := range cmd.Commands() {
			collect(child)
		}
	}
	collect(root)

	best := root
	depth := 0
	for _, cmd := range commands[1:] {
		path := strings.Fields(cmd.CommandPath())[1:]
		if (len(path) > depth || best.Name() == "help") && matchesHelpPath(cmd, path, args, values) {
			best, depth = cmd, len(path)
		}
	}
	best.InitDefaultHelpFlag()
	best.InitDefaultVersionFlag()
	return best
}

func matchesHelpPath(cmd *cobra.Command, path, args []string, values map[string]bool) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			if values[arg] && i+1 < len(args) && !startsOption(cmd, args[i+1]) {
				if f := argumentFlag(cmd, arg); f == nil || f.NoOptDefVal == "" {
					i++
				}
			}
			continue
		}
		if strings.TrimSpace(arg) == "" || (arg == "help" && path[0] != "help") {
			continue
		}
		if arg != path[0] {
			return false
		}
		path = path[1:]
		if len(path) == 0 {
			return true
		}
	}
	return false
}

func argumentFlag(cmd *cobra.Command, arg string) *pflag.Flag {
	if name, ok := strings.CutPrefix(arg, "--"); ok {
		return cmd.Flag(name)
	}
	if len(arg) == 2 && arg[0] == '-' {
		return cmd.Flags().ShorthandLookup(arg[1:])
	}
	return nil
}

var longOption = regexp.MustCompile(`^--[A-Za-z][A-Za-z0-9-]*(=.*)?$`)

// Catch misspelled long options without treating negative numbers or bullets as flags.
func startsOption(cmd *cobra.Command, arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return arg == "--" || longOption.MatchString(arg) || argumentFlag(cmd, name) != nil
}

func validateArguments(cmd *cobra.Command, args []string) error {
	// pflag accepts another option (even "--") as a separate value.
	for i, arg := range args {
		if arg == "--" {
			break
		}
		if i+1 == len(args) || !startsOption(cmd, args[i+1]) {
			continue
		}
		if f := argumentFlag(cmd, arg); f != nil && f.NoOptDefVal == "" {
			return fmt.Errorf("%s needs a value. Use --%s=value to pass a flag literally", arg, f.Name)
		}
	}

	// Inspect each occurrence before repeated flags overwrite or append values.
	flags := cmd.Flags()
	err := flags.ParseAll(args, func(f *pflag.Flag, value string) error {
		if value == "" && allowsEmptyValue(cmd, f.Name) {
			return nil
		}
		if strings.TrimSpace(value) == "" {
			return missingValue(f)
		}
		if f.Value.Type() == "stringSlice" {
			fields, _ := csv.NewReader(strings.NewReader(value)).Read()
			for _, field := range fields {
				if strings.TrimSpace(field) == "" {
					return missingValue(f)
				}
			}
		}
		return nil
	})
	if missing, ok := errors.AsType[*pflag.ValueRequiredError](err); ok {
		return missingValue(missing.GetFlag())
	}
	if _, ok := errors.AsType[*pflag.NotExistError](err); ok {
		return fmt.Errorf("%w. Put positional arguments starting with '-' after --", err)
	}
	if err != nil {
		return err
	}
	for _, arg := range flags.Args() {
		if strings.TrimSpace(arg) == "" {
			return fmt.Errorf("%s needs a nonblank argument. See %s --help", cmd.CommandPath(), cmd.CommandPath())
		}
	}
	// Without an Args rule Cobra drops extra words, so `messages list JID` reads
	// every chat and `chats cleanup JID` covers more than that chat.
	if cmd.Args == nil && cmd.Runnable() && cmd.Name() != "help" && flags.NArg() > 0 {
		return fmt.Errorf("%s takes no arguments, got %q. See %s --help", cmd.CommandPath(), flags.Arg(0), cmd.CommandPath())
	}
	return nil
}

func missingValue(f *pflag.Flag) error {
	return fmt.Errorf("--%s needs a value. Use --%s=value", f.Name, f.Name)
}

func allowsEmptyValue(cmd *cobra.Command, name string) bool {
	switch cmd.CommandPath() + " --" + name {
	case "wacli send react --reaction", "wacli messages forward --caption",
		"wacli groups topic --text", "wacli groups description --text",
		"wacli send location --name":
		return true
	}
	return false
}
