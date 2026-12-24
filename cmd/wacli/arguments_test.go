package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestArgumentRegistry(t *testing.T) {
	root, _ := newRootCmd()
	root.PersistentPreRun = func(cmd *cobra.Command, _ []string) {
		t.Fatalf("unexpected dispatch to %s", cmd.CommandPath())
	}
	unique := make(map[*pflag.Flag]bool)
	// Only these exact command/option pairs document a literal empty string.
	exceptions := map[string]bool{
		"send react --reaction":      true,
		"messages forward --caption": true,
		"groups topic --text":        true,
		"groups description --text":  true,
		"send location --name":       true,
	}
	var commands, options, values, targets, checks int
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		commands++
		cmd.InitDefaultHelpFlag()
		cmd.InitDefaultVersionFlag()
		path := strings.Fields(cmd.CommandPath())[1:]
		check := func(wantHelp bool, bad string, tail ...string) {
			t.Helper()
			checks++
			args := slices.Concat(path, tail)
			got, err := checkArguments(root, args)
			if wantHelp {
				if got != cmd || err != nil {
					t.Errorf("%q: expected help for %s, error %v", args, cmd.CommandPath(), err)
				}
			} else if got != nil || (bad == "" && err != nil) || (bad != "" && (err == nil || !strings.Contains(err.Error(), bad))) {
				t.Errorf("%q: expected %q, got help=%t, error %v", args, bad, got != nil, err)
			}
		}
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			options++
			flag := "--" + f.Name
			key := strings.TrimPrefix(cmd.CommandPath()+" "+flag, "wacli ")
			for _, h := range []string{"--help", "-h"} {
				check(true, "", flag, h)
			}
			check(false, flag, flag+"=  ")
			if cmd.LocalFlags().Lookup(f.Name) != nil {
				early := []string{flag}
				if f.NoOptDefVal == "" {
					early = append(early, "value")
				}
				args := slices.Concat(early, path, []string{"-h"})
				checks++
				if got, err := checkArguments(root, args); got != cmd || err != nil {
					t.Errorf("%q: expected help for %s, error %v", args, cmd.CommandPath(), err)
				}
			}
			if f.NoOptDefVal != "" {
				check(false, flag, flag+"=")
				return
			}
			values++
			unique[f] = true
			check(false, flag, flag)
			check(false, flag, flag, " \t\u2003")
			for _, value := range []string{"-1.5", "-1001234567", "- first item"} {
				check(false, "", flag, value)
			}
			missing := flag + " needs a value"
			check(false, missing, flag, "--unknown-flag")
			cmd.Flags().VisitAll(func(next *pflag.Flag) {
				spellings := []string{"--" + next.Name}
				if next.Shorthand != "" {
					spellings = append(spellings, "-"+next.Shorthand)
				}
				for _, spelling := range spellings {
					if spelling != "-h" && spelling != "--help" { // Standalone help wins above.
						check(false, missing, flag, spelling)
					}
					check(false, missing, flag, spelling+"=value")
				}
			})
			check(false, flag, flag+"= ", flag, "another")
			want := flag
			if exceptions[key] {
				want = ""
				delete(exceptions, key)
			}
			check(false, want, flag, "")
			check(false, want, flag+"=")
		})
		if cmd.Args != nil && cmd.ValidateArgs([]string{"target"}) == nil {
			targets++
			// Cobra validates the required count before the persistent pre-run hook.
			checks++
			root.SetArgs(path)
			if err := root.Execute(); err == nil {
				t.Errorf("%s accepted a missing argument", cmd.CommandPath())
			}
			check(false, "nonblank", "")
			check(false, "nonblank", " \t")
			check(false, "nonblank", "--", " ")
			check(true, "", "target", "--help")
			check(false, "", "--", "-h")
		}
		for _, sub := range cmd.Commands() {
			visit(sub)
		}
	}
	visit(root)
	if len(exceptions) != 0 {
		t.Errorf("missing documented options: %v", exceptions)
	}
	t.Logf("%d commands, %d options including inherited (%d value options, %d distinct), %d commands requiring positionals, %d checks", commands, options, values, len(unique), targets, checks)
}

func TestArgumentBoundaries(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		wantHelp string
		wantErr  string
	}{
		{[]string{"-h", "groups", "participants", "add"}, "wacli groups participants add", ""},
		{[]string{"groups", "--help", "participants", "add"}, "wacli groups participants add", ""},
		{[]string{"help", "messages", "export", "--help"}, "wacli messages export", ""},
		{[]string{"messages", "--asc", "list", "-h"}, "wacli messages list", ""},
		{[]string{"messages", "--sender", "export", "list", "-h"}, "wacli messages list", ""},
		{[]string{"--store", "--account", "work", "messages", "export", "--output", "-h"}, "wacli messages export", ""},
		{[]string{"help", "sync", "-h"}, "wacli sync", ""},
		{[]string{"groups", "--community", "123@g.us", "community", "link", "-h"}, "wacli groups community link", ""},
		{[]string{"--store", "messages", "groups", "--help"}, "wacli groups", ""},
		{[]string{"messages", "search", "query", "--limit", "bogus", "-h"}, "wacli messages search", ""},
		{[]string{"contacts", "alias", "--jid", "--help", "set"}, "wacli contacts alias set", ""},
		{[]string{"--account=", "messages", "list", "--help"}, "wacli messages list", ""},
		{[]string{"messages", "list", "--chat=", "--chat", "valid"}, "", "--chat"},
		{[]string{"history", "coverage", "--chat=one, "}, "", "--chat"},
		{[]string{"contacts", "resolve", "one", " "}, "", "nonblank"},
		{[]string{"messages", "search", "-query"}, "", "after --"},
		{[]string{"messages", "list", "123@g.us"}, "", "takes no arguments"},
		{[]string{"messages", "list", "--limit", "5", "--", "123@g.us"}, "", "takes no arguments"},
		{[]string{"chats", "cleanup", "123@g.us", "--confirm"}, "", "takes no arguments"},
		{[]string{"help", "messages", "list"}, "", ""},
		{[]string{"messages", "export", "--output", "--", "-h"}, "", "--output=value"},
		{[]string{"messages", "export", "--output=--help"}, "", ""},
		{[]string{"send", "location", "--latitude", "-33.8", "--longitude=-0.0015"}, "", ""},
		{[]string{"send", "contact", "--vcard", "-"}, "", ""},
		{[]string{"send", "text", "--message", "-foo bar"}, "", ""},
		{[]string{"send", "text", "--message", "-5d"}, "", ""},
		{[]string{"send", "text", "--message", "- milk\n- eggs"}, "", ""},
		{[]string{"send", "text", "--message", "--two words"}, "", ""},
		{[]string{"send", "text", "--message", "--status=ready\n- milk"}, "", ""},
		{[]string{"send", "text", "--message", "--json=true\n- milk"}, "", "--message=value"},
		{[]string{"send", "text", "--message", "--123"}, "", ""},
		{[]string{"send", "text", "--message", "--jsn=1"}, "", "--message=value"},
		{[]string{"send", "text", "--message=--help"}, "", ""},
		{[]string{"messages", "search", "--", "--help"}, "", ""},
		{[]string{"__complete", "messages", ""}, "", ""},
	} {
		root, _ := newRootCmd()
		help, err := checkArguments(root, tc.args)
		path := ""
		if help != nil {
			path = help.CommandPath()
		}
		if path != tc.wantHelp || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%q: help %q, error %v", tc.args, path, err)
		}
	}
}

func TestArgumentErrorsRespectOutputMode(t *testing.T) {
	for _, mode := range []string{"--events", "--json"} {
		for _, args := range [][]string{{mode, "--store=", "messages", "list"}, {"messages", "export", "--output", mode}} {
			raw := captureRootStderr(t, func() {
				if err := execute(args); err == nil {
					t.Fatal("accepted missing value")
				}
			})
			if !json.Valid([]byte(raw)) || !strings.Contains(raw, "needs a value") {
				t.Errorf("%q: %q", args, raw)
			}
		}
	}
}

func TestArgumentShorthandBoundary(t *testing.T) {
	root, _ := newRootCmd()
	root.PersistentFlags().StringP("other", "o", "", "test shorthand")
	for _, arg := range []string{"-o", "-o=value", "-other", "-o text"} {
		help, err := checkArguments(root, []string{"send", "text", "--message", arg})
		wantMissing := arg == "-o" || arg == "-o=value"
		if help != nil || (err != nil) != wantMissing || (err != nil && !strings.Contains(err.Error(), "--message needs a value")) {
			t.Errorf("value %q: unexpected help or error %v", arg, err)
		}
	}
}
