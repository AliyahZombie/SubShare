package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/AliyahZombie/SubShare/internal/cli/shell"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/core/targets/antigravity"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

func (c *commandLine) antigravityCommands(runner, app *cobra.Command) {
	// The managed agy shim and its explicit shortcuts belong only to agy.
	onlyAGY := func(*cobra.Command, []string) error {
		flags := c.root.PersistentFlags()
		if flags.Changed("app") && c.appID != antigravity.ID {
			return errors.New("agy_only: this command is specific to --app agy")
		}
		return flags.Set("app", antigravity.ID)
	}
	runner.Aliases = []string{"run-agy"}
	app.Aliases = []string{"run-agy-app"}
	for _, cmd := range []*cobra.Command{runner, app} {
		cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
			if cmd.CalledAs() != cmd.Name() {
				return onlyAGY(cmd, args)
			}
			return nil
		}
	}
	shim := commandGroup("shim", "Manage the optional agy shell integration")
	type shimAction func(*shell.Manager, []string) error
	shimCommand := func(use, desc string, check cobra.PositionalArgs, fn shimAction) *cobra.Command {
		return c.targetCommand(use, desc, check, func(_ context.Context, target *targets.Target, args []string) error {
			if !target.Info().CLI {
				return errors.New("shim_unavailable: the agy CLI is unavailable in this build")
			}
			dir, err := privatefs.Open(c.core.Diagnostics().StateDir)
			if err != nil {
				return err
			}
			defer dir.Close()
			return fn(&shell.Manager{Dir: dir}, args)
		})
	}
	shim.AddCommand(shimCommand("status", "Inspect the agy shim and PATH", cobra.NoArgs, func(m *shell.Manager, args []string) error {
		v, e := m.ShimStatus()
		if e != nil {
			return e
		}
		return c.write(v, fmt.Sprintf("Shim: %s\nPath: %s\nIn PATH: %t", v.State, v.ShimPath, v.InPath))
	}))
	for _, action := range []string{"install", "repair", "remove"} {
		shim.AddCommand(shimCommand(action, action+" the agy shim", cobra.NoArgs, func(m *shell.Manager, args []string) error {
			out := c.out
			if c.json || c.quiet {
				out = io.Discard
			}
			if e := m.Shim(action, out); e != nil {
				return e
			}
			if c.json {
				return c.write(map[string]string{"action": action}, "")
			}
			return nil
		}))
	}
	shim.AddCommand(shimCommand("shell-rc ACTION SHELL", "Preview, apply or remove a shell configuration block", cobra.ExactArgs(2), func(m *shell.Manager, args []string) error {
		var v shell.ShellRCPreview
		var e error
		switch args[0] {
		case "preview":
			v, e = m.PreviewShellRC(args[1], "apply")
		case "apply":
			v, e = m.ApplyShellRC(args[1])
		case "remove":
			v, e = m.RemoveShellRC(args[1])
		default:
			c.exit = 2
			return errors.New("shell_action: expected preview, apply or remove")
		}
		if e != nil {
			return e
		}
		return c.write(v, "")
	}))
	shim.PersistentPreRunE = onlyAGY
	c.root.AddCommand(shim)
}
