package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/native"
)

type targetAction func(context.Context, *targets.Target, []string) error

func (c *commandLine) targetCommand(use, desc string, check cobra.PositionalArgs, fn targetAction) *cobra.Command {
	return c.command(use, desc, check, func(ctx context.Context, args []string) error {
		target := c.core.Targets.Default()
		if c.root.PersistentFlags().Changed("app") {
			var err error
			target, err = c.core.Targets.Get(c.appID)
			if err != nil {
				c.exit = 2
				return err
			}
		}
		return fn(ctx, target, args)
	})
}

func (c *commandLine) local() {
	c.root.PersistentFlags().StringVar(&c.appID, "app", "", "Local application ID (default: first in subshare apps), place before run or run-app")

	apps := c.command("apps", "List registered local applications and capabilities", cobra.NoArgs, func(context.Context, []string) error {
		all := c.core.Targets.List()
		var b strings.Builder
		for _, a := range all {
			var kinds []string
			if a.CLI {
				kinds = append(kinds, "cli")
			}
			if a.Desktop {
				kinds = append(kinds, "desktop")
			}
			fmt.Fprintf(&b, "%-16s %-20s %s\n", a.ID, a.Name, strings.Join(kinds, ", "))
		}
		return c.write(all, b.String())
	})
	config := commandGroup("config", "Manage paths for the selected application")
	update := func(ctx context.Context, t *targets.Target, args []string) error {
		kind, ok := map[string]string{"cli-path": targets.TargetKindCLI, "app-path": targets.TargetKindApp}[args[0]]
		if !ok {
			c.exit = 2
			return errors.New("config_key: choose cli-path or app-path")
		}
		value := ""
		if len(args) > 1 {
			value = args[1]
		}
		cfg, err := t.SetTargetPath(ctx, kind, value)
		if err != nil {
			return err
		}
		return c.write(cfg, "")
	}
	config.AddCommand(
		c.targetCommand("get", "Show native target configuration", cobra.NoArgs, func(_ context.Context, t *targets.Target, _ []string) error {
			cfg, err := t.LoadConfig()
			if err != nil {
				return err
			}
			return c.write(cfg, "")
		}),
		c.targetCommand("set KEY PATH", "Validate and set cli-path or app-path", cobra.ExactArgs(2), update),
		c.targetCommand("clear KEY", "Clear an explicit executable path", cobra.ExactArgs(1), update),
		c.targetCommand("reset", "Reset only this application's executable paths", cobra.NoArgs, func(_ context.Context, t *targets.Target, _ []string) error {
			cfg, err := t.Reset()
			if err != nil {
				return err
			}
			return c.write(cfg, "")
		}))
	detect := c.targetCommand("detect", "Detect native application paths and versions", cobra.NoArgs, func(ctx context.Context, target *targets.Target, _ []string) error {
		v, e := target.DetectTargets(ctx)
		if e != nil {
			return e
		}
		var b strings.Builder
		fmt.Fprintln(&b, c.heading(v.Application.Name+" · "+v.Platform))
		for _, t := range []*targets.TargetStatus{v.CLI, v.App} {
			if t == nil {
				continue
			}
			fmt.Fprintf(&b, "%-5s %-20s %-12s %s\n", t.Kind, t.Status, clean(t.Version), clean(t.ResolvedPath))
			if t.ErrorDetail != "" {
				fmt.Fprintln(&b, clean(t.ErrorDetail))
			}
		}
		return c.write(v, b.String())
	})
	doctor := c.targetCommand("doctor", "Show local diagnostics without disclosing keys", cobra.NoArgs, func(ctx context.Context, target *targets.Target, _ []string) error {
		d := c.core.Diagnostics()
		if _, e := c.core.Profiles(); e != nil {
			return e
		}
		report, e := target.DetectTargets(ctx)
		if e != nil {
			return e
		}
		legacy, err := c.core.LegacyStatus()
		if err != nil {
			return err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "SubShare %s (%s)\nState: %s\nStorage: %s\nApplication: %s\n", d.Version, d.Platform, d.StateDir, d.Storage, report.Application.Name)
		if report.CLI != nil {
			fmt.Fprintln(&b, "Native CLI:", report.CLI.Status)
		}
		if report.App != nil {
			fmt.Fprintln(&b, "App:", report.App.Status)
		}
		if legacy.Pending {
			fmt.Fprintln(&b, "Previous client state needs attention. Preview with subshare recover-local.")
		}
		return c.write(struct {
			Legacy      core.LegacyStatus     `json:"legacy"`
			Diagnostics core.Diagnostics      `json:"diagnostics"`
			Targets     targets.TargetsReport `json:"targets"`
		}{legacy, d, report}, b.String())
	})
	runner := c.targetCommand("run [arguments...]", "Run the native CLI using the selected server or local mode", cobra.ArbitraryArgs, func(ctx context.Context, t *targets.Target, args []string) error {
		path, e := t.Resolve(targets.TargetKindCLI)
		if e != nil {
			return e
		}
		run, err := c.core.PrepareCLI(ctx, t.Info().ID)
		if err != nil {
			return err
		}
		if run != nil {
			defer run.Close()
		}
		cmd := native.Command(path, args...)
		if run != nil {
			cmd.Env = run.Environment()
		}
		code, err := native.Run(ctx, cmd, c.input, c.out, c.stderr)
		c.childExit = code
		return err
	})
	app := c.targetCommand("run-app [arguments...]", "Start the application using the selected server or local mode", cobra.ArbitraryArgs, func(ctx context.Context, t *targets.Target, args []string) error {
		l, err := c.core.Launcher(t.Info().ID)
		if err != nil {
			return err
		}
		if len(args) > 0 && args[0] == "--detach" {
			args = args[1:]
		} else if len(args) > 0 && args[0] == "--foreground" {
			c.childExit, err = l.RunForeground(ctx, args[1:], c.input, c.out, c.stderr)
			return err
		}
		state, err := l.Launch(ctx, args)
		if err != nil {
			return err
		}
		return c.write(state, fmt.Sprintf("%s started (PID %d)", t.Info().Name, state.PID))
	})
	runner.DisableFlagParsing = true
	app.DisableFlagParsing = true
	c.root.AddCommand(apps, config, detect, doctor, runner, app, c.recoverLocal(), c.recoverNative())
	c.antigravityCommands(runner, app)
}

func (c *commandLine) recoverLocal() *cobra.Command {
	var apply bool
	cmd := c.command("recover-local", "Preview or retire a previous client selection without the old executable", cobra.NoArgs, func(ctx context.Context, _ []string) error {
		status, err := c.core.LegacyStatus()
		if err != nil {
			return err
		}
		if !apply {
			text := "No previous client selection needs recovery."
			if status.Pending {
				text = "Previous client state found. Run subshare recover-local --apply to back it up and reset the old selection to local. Existing profiles and sign-ins are preserved."
				if status.Damaged {
					text = "The previous state file is unreadable as a valid selection. It will be archived intact. " + text
				}
			}
			if status.HasProfiles {
				text += "\nUse subshare login to reconnect to an old server with your own API key."
			}
			return c.write(status, text)
		}
		result, err := c.core.RecoverLocal(ctx, status.Revision)
		if err != nil {
			return err
		}
		text := "No changes needed. The previous client has no pending selection."
		if result.Archive != "" {
			text = "Previous client reset to local. State backed up in " + result.Archive + "."
			if result.MarkerRetired || result.Status.HasBackup {
				text += " Sign in through the native application if prompted."
			}
		}
		return c.write(result, text)
	})
	cmd.Flags().BoolVar(&apply, "apply", false, "Archive and reset the previous selection, preserving current client settings")
	return cmd
}

func (c *commandLine) recoverNative() *cobra.Command {
	var apply bool
	cmd := c.targetCommand("recover-native", "Inspect or restore an interrupted native application session", cobra.NoArgs, func(ctx context.Context, target *targets.Target, _ []string) error {
		status, err := c.core.NativeRecovery(target.Info().ID)
		if err != nil {
			return err
		}
		if !apply {
			return c.write(status, "")
		}
		status, err = c.core.RecoverNative(ctx, target.Info().ID)
		if err != nil {
			return err
		}
		return c.write(status, "Native profile restored.")
	})
	cmd.Flags().BoolVar(&apply, "apply", false, "Restore the original native profile after an interrupted session")
	return cmd
}
