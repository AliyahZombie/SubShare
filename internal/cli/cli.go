// Package cli adapts the shared client to terminals and scripts.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/AliyahZombie/SubShare/internal/buildinfo"
	"github.com/AliyahZombie/SubShare/internal/core"
)

type commandLine struct {
	input       *os.File
	out, stderr io.Writer
	root        *cobra.Command
	core        *core.Core
	open        func(core.Options) (*core.Core, error)
	stateDir    string
	appID       string

	json            bool
	quiet           bool
	noColor         bool
	nonInteractive  bool
	verbose         bool
	exit, childExit int
}

func Execute(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) int {
	return run(ctx, args, in, out, stderr, core.Open)
}

func run(ctx context.Context, args []string, in *os.File, out, stderr io.Writer, open func(core.Options) (*core.Core, error)) int {
	c := &commandLine{input: in, out: out, stderr: stderr, open: open, exit: 2}
	cmd := &cobra.Command{Use: "subshare", Short: "SubShare account, billing and native applications",
		Args: cobra.NoArgs, RunE: commandHelp,
		Long:    "Manage SubShare accounts and local applications.\nSign in with subshare login --server https://gateway.example --name NAME.",
		Version: buildinfo.Version, SilenceUsage: true, SilenceErrors: true,
		// Parse parent options before the passthrough commands disable parsing.
		TraverseChildren: true}
	c.root = cmd
	cmd.SetArgs(args)
	cmd.SetIn(in)
	cmd.SetOut(out)
	cmd.SetErr(stderr)
	cmd.SetVersionTemplate("subshare {{.Version}}\n")
	cmd.CompletionOptions.DisableDescriptions = false
	flags := cmd.PersistentFlags()
	flags.StringVar(&c.stateDir, "state-dir", "", "Private directory (default SUBSHARE_STATE_DIR or ~/.subshare)")
	flags.BoolVar(&c.json, "json", false, "Emit machine-readable JSON")
	flags.BoolVarP(&c.quiet, "quiet", "q", false, "Suppress informational output")
	flags.BoolVar(&c.noColor, "no-color", false, "Disable styled output")
	flags.BoolVar(&c.nonInteractive, "non-interactive", false, "Never prompt on a terminal")
	flags.BoolVarP(&c.verbose, "verbose", "v", false, "Print additional diagnostics to stderr")
	cmd.AddCommand(&cobra.Command{Use: "version", Short: "Print the build version", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		return c.write(map[string]string{"version": buildinfo.Version}, "subshare "+buildinfo.Version)
	}})
	c.profiles()
	c.account()
	c.local()
	c.root.AddCommand(c.tui())
	err := cmd.ExecuteContext(ctx)
	if c.core != nil {
		if closeErr := c.core.Close(); err == nil && closeErr != nil {
			err = closeErr
			c.exit = 1
		}
	}
	if err != nil {
		if c.json {
			_ = json.NewEncoder(stderr).Encode(map[string]string{"error": err.Error()})
		} else {
			fmt.Fprintln(stderr, err)
		}
		return c.exit
	}
	return c.childExit
}

// Traversal otherwise treats an unknown subcommand as a successful help
// request. Reject extra arguments while retaining help on an empty group.
func commandHelp(cmd *cobra.Command, _ []string) error { return cmd.Help() }

func commandGroup(name, description string) *cobra.Command {
	return &cobra.Command{Use: name, Short: description, Args: cobra.NoArgs, RunE: commandHelp}
}

type action func(context.Context, []string) error

func (c *commandLine) command(use, desc string, check cobra.PositionalArgs, f action) *cobra.Command {
	return &cobra.Command{Use: use, Short: desc, Args: check, RunE: func(cmd *cobra.Command, args []string) error {
		c.exit = 1
		client, e := c.open(core.Options{StateDir: c.stateDir, Kind: core.CLI})
		if e != nil {
			return e
		}
		c.core = client
		if c.verbose {
			fmt.Fprintf(c.stderr, "client=%s state=%s\n", buildinfo.Version, c.core.Diagnostics().StateDir)
		}
		return f(cmd.Context(), args)
	}}
}
func tty(w io.Writer) bool { f, ok := w.(*os.File); return ok && term.IsTerminal(int(f.Fd())) }
func (c *commandLine) interactive() bool {
	return !c.json && !c.nonInteractive && tty(c.input) && tty(c.stderr)
}
func (c *commandLine) write(value any, text string) error {
	if c.json || text == "" {
		if c.quiet && !c.json {
			return nil
		}
		return json.NewEncoder(c.out).Encode(value)
	}
	if c.quiet {
		return nil
	}
	_, e := fmt.Fprintln(c.out, strings.TrimRight(text, "\n"))
	return e
}
func (c *commandLine) piped(value any, text string) error {
	if !tty(c.out) {
		text = ""
	}
	return c.write(value, text)
}
func (c *commandLine) heading(v string) string {
	if c.noColor || os.Getenv("NO_COLOR") != "" || !tty(c.out) {
		return v
	}
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ef6820")).Render(v)
}
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
func (c *commandLine) key() (string, error) {
	if tty(c.input) {
		if c.nonInteractive {
			return "", errors.New("stdin_required: pipe the SubShare key to standard input")
		}
		fmt.Fprint(c.stderr, "SubShare API Key: ")
		v, e := term.ReadPassword(int(c.input.Fd()))
		fmt.Fprintln(c.stderr)
		if e != nil {
			return "", e
		}
		return strings.TrimSpace(string(v)), nil
	}
	line, e := bufio.NewReader(io.LimitReader(c.input, 1024)).ReadString('\n')
	if e != nil && !errors.Is(e, io.EOF) {
		return "", e
	}
	return strings.TrimSpace(line), nil
}
func (c *commandLine) login(use string) *cobra.Command {
	var name, server string
	var replace bool
	cmd := c.command(use+" --server URL --name NAME", "Validate an API key and select this server for the CLI", cobra.NoArgs, func(ctx context.Context, args []string) error {
		if strings.TrimSpace(name) == "" || server == "" {
			c.exit = 2
			return errors.New("login_arguments: subshare login --server https://gateway.example --name NAME")
		}
		if !core.ValidName(name) {
			return errors.New("invalid_profile_name: choose a valid server name other than local")
		}
		key, err := c.key()
		if err != nil {
			return err
		}
		p, e := c.core.Login(ctx, name, server, key, replace)
		if e != nil {
			return e
		}
		return c.write(p, "login_complete")
	})
	cmd.Flags().StringVar(&name, "name", "", "Required profile name")
	cmd.Flags().StringVar(&server, "server", "", "Required HTTPS origin")
	cmd.Flags().BoolVar(&replace, "replace", false, "Replace a previously saved server with this name")
	return cmd
}

func (c *commandLine) profiles() {
	group := commandGroup("profile", "Manage shared server profiles")
	list := func(context.Context, []string) error {
		p, err := c.core.Profiles()
		if err != nil {
			return err
		}
		var b strings.Builder
		fmt.Fprintln(&b, c.heading("Servers"))
		for _, v := range append([]core.Profile{{Name: core.Local}}, p.Profiles...) {
			mark := " "
			if v.Name == p.Active {
				mark = "*"
			}
			fmt.Fprintf(&b, "%s %-18s %-18s %s\n", mark, v.Name, clean(v.Label), v.Server)
		}
		return c.write(p, b.String())
	}
	pick := func(ctx context.Context, args []string) error {
		var name string
		if len(args) > 0 {
			name = args[0]
		} else {
			if !c.interactive() {
				c.exit = 2
				return errors.New("profile_required: supply a server name or local")
			}
			p, e := c.core.Profiles()
			if e != nil {
				return e
			}
			options := []huh.Option[string]{huh.NewOption("Local", core.Local)}
			for _, v := range p.Profiles {
				options = append(options, huh.NewOption(v.Name+" · "+v.Server, v.Name))
			}
			form := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().Title("Select server for CLI").Options(options...).Value(&name)))
			if e = form.WithInput(c.input).WithOutput(c.stderr).RunWithContext(ctx); e != nil {
				return e
			}
		}
		p, e := c.core.Select(name)
		if e != nil {
			return e
		}
		return c.write(p, "Selected "+p.Active)
	}
	remove := func(ctx context.Context, args []string) error {
		name := ""
		if len(args) > 0 {
			name = args[0]
		}
		p, e := c.core.Remove(name)
		if e != nil {
			return e
		}
		return c.write(p, "logout_complete")
	}
	group.AddCommand(c.command("list", "List servers and the CLI selection", cobra.NoArgs, list),
		c.login("add"), c.command("use [name]", "Choose a CLI server or local", cobra.MaximumNArgs(1), pick),
		c.command("remove NAME", "Forget this server and its key on both clients", cobra.ExactArgs(1), remove))
	c.root.AddCommand(group, c.login("login"), c.command("use [name]", "Set CLI selection", cobra.MaximumNArgs(1), pick),
		c.command("logout", "Forget the selected CLI server on both clients", cobra.NoArgs, remove),
		c.command("status", "Show the current CLI selection", cobra.NoArgs, func(context.Context, []string) error {
			p, e := c.core.Profiles()
			if e != nil {
				return e
			}
			text := c.heading("SubShare") + "\nProfile   " + p.Active
			for _, v := range p.Profiles {
				if v.Name == p.Active {
					text += "\nServer    " + v.Server + "\nAccount   " + clean(v.Label)
				}
			}
			return c.piped(p, text)
		}))
}
