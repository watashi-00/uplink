package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/spf13/cobra"

	"uplink/internal/check"
	"uplink/internal/config"
	"uplink/internal/render"
	"uplink/internal/tui"
)

var version = "0.1.0-dev"

var (
	flagQuick      bool
	flagFull       bool
	flagSamples    int
	flagTimeout    time.Duration
	flagDownloadMB int64
	flagUploadMB   int64
	flagJSON       bool
	flagPlain      bool
	flagNoColor    bool
	flagSave       string
	flagWatch      time.Duration
	flagInterval   time.Duration
	flagTrace      bool
	flagNoTrace    bool

	exitCode int
)

func main() {
	root := newRootCommand()
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, errorStyle.Render("error: ")+err.Error())
		os.Exit(2)
	}
	os.Exit(exitCode)
}

var (
	errorStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#8B8B9E"))
	keyStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#C4B5FD")).Bold(true)
)

func newRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "uplink",
		Short: "End-to-end internet validation with a live terminal dashboard",
		Long: strings.Join([]string{
			keyStyle.Render("UPLINK") + " validates a connection from the local link to real payloads.",
			"",
			"It measures the interface and gateway, DNS resolvers, latency, jitter and loss,",
			"TCP and TLS reachability, HTTP with captive-portal detection, IPv6, download",
			"and upload speed, bufferbloat under load, wireless link stability, and route",
			"path with traceroute and path MTU. Every check is unprivileged and works on",
			"Windows, macOS and Linux.",
			"",
			dimStyle.Render("Run without flags for the interactive dashboard. Exit code is 1 when any check fails."),
		}, "\n"),
		Example: strings.Join([]string{
			"  uplink                     # interactive dashboard",
			"  uplink --quick             # fast pass (small transfers, fewer samples)",
			"  uplink --full              # thorough pass (75 MB down, 10 MB up)",
			"  uplink --json > report.json",
			"  uplink --plain --save report.json",
			"  uplink --watch 30m --interval 5s --save soak.json",
			"  uplink compare baseline.json current.json",
			"  uplink completion zsh > ~/.zsh/completions/_uplink",
		}, "\n"),
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          run,
	}

	root.SetVersionTemplate("uplink {{.Version}}\n")
	root.CompletionOptions.DisableDefaultCmd = true

	flags := root.Flags()
	flags.BoolVar(&flagQuick, "quick", false, "quick pass: fewer samples and smaller transfers")
	flags.BoolVar(&flagFull, "full", false, "thorough pass: more samples and larger transfers")
	flags.IntVar(&flagSamples, "samples", 0, "probes per latency target (2-200)")
	flags.DurationVar(&flagTimeout, "timeout", 0, "timeout for a single network operation (e.g. 5s)")
	flags.Int64Var(&flagDownloadMB, "download-mb", 0, "download test size in megabytes (max 500)")
	flags.Int64Var(&flagUploadMB, "upload-mb", 0, "upload test size in megabytes (max 200)")
	flags.BoolVar(&flagJSON, "json", false, "print the full report as JSON and exit")
	flags.BoolVar(&flagPlain, "plain", false, "disable the interactive dashboard")
	flags.BoolVar(&flagNoColor, "no-color", false, "disable ANSI colors")
	flags.StringVar(&flagSave, "save", "", "write the JSON report to this path when the run ends")
	flags.DurationVar(&flagWatch, "watch", 0, "soak mode: keep probing for this long (e.g. 30m) and summarise stability")
	flags.DurationVar(&flagInterval, "interval", 5*time.Second, "pause between probe rounds in --watch mode")
	flags.BoolVar(&flagTrace, "trace", false, "force the hop-by-hop route trace (default: on except in --quick)")
	flags.BoolVar(&flagNoTrace, "no-trace", false, "skip the hop-by-hop route trace (path MTU is still measured)")

	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintf(cmd.OutOrStdout(), "uplink %s\n", version)
			return nil
		},
	})

	root.AddCommand(newCompareCommand())
	root.AddCommand(newCompletionCommand(root))

	return root
}

func newCompletionCommand(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		Short:     "Generate a shell completion script",
		Long:      "Prints a completion script for the requested shell to stdout.",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			switch args[0] {
			case "bash":
				return root.GenBashCompletion(out)
			case "zsh":
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(out)
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
}

func newCompareCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "compare BEFORE.json AFTER.json",
		Short: "Diff two saved JSON reports check by check",
		Long: strings.Join([]string{
			"Compares two reports written by --save or --json.",
			"For every check it shows status and score changes, changed metrics,",
			"plus context such as public IP, Wi-Fi link, gateway and link events.",
		}, "\n"),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagNoColor || os.Getenv("NO_COLOR") != "" {
				lipgloss.SetColorProfile(termenv.Ascii)
			}
			before, err := render.LoadReport(args[0])
			if err != nil {
				return err
			}
			after, err := render.LoadReport(args[1])
			if err != nil {
				return err
			}
			diff := render.Compare(before, after)
			if asJSON {
				return render.CompareJSON(cmd.OutOrStdout(), diff)
			}
			render.PlainCompare(cmd.OutOrStdout(), diff)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the diff as JSON")
	return cmd
}

func run(cmd *cobra.Command, _ []string) error {
	check.Version = version

	if flagQuick && flagFull {
		return fmt.Errorf("--quick and --full cannot be combined")
	}
	profile := config.ProfileStandard
	if flagQuick {
		profile = config.ProfileQuick
	}
	if flagFull {
		profile = config.ProfileFull
	}

	opts, err := config.Build(profile, flagSamples, flagTimeout, flagDownloadMB, flagUploadMB)
	if err != nil {
		return err
	}
	if err := applyTraceFlags(&opts); err != nil {
		return err
	}

	if flagNoColor || os.Getenv("NO_COLOR") != "" {
		lipgloss.SetColorProfile(termenv.Ascii)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if flagWatch != 0 || cmd.Flags().Changed("watch") {
		if flagWatch <= 0 {
			return fmt.Errorf("--watch must be a positive duration (e.g. 30m)")
		}
		if flagInterval < 200*time.Millisecond {
			return fmt.Errorf("--interval must be at least 200ms")
		}
		progress := &progressPrinter{enabled: !flagJSON && isTerminal(os.Stderr)}
		report := check.RunSoak(ctx, check.SoakOptions{
			Interval: flagInterval,
			Duration: flagWatch,
			Timeout:  opts.Timeout,
			Domains:  opts.Domains,
		}, progress.handle)
		progress.done()
		if flagJSON {
			if err := render.JSON(os.Stdout, report); err != nil {
				return err
			}
		} else {
			render.Plain(os.Stdout, report)
		}
		if flagSave != "" {
			if err := writeReport(flagSave, report); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, dimStyle.Render("report saved to ")+flagSave)
		}
		if report.Summary.Fail > 0 {
			exitCode = 1
		}
		return nil
	}

	interactive := !flagJSON && !flagPlain && isTerminal(os.Stdout) && isTerminal(os.Stdin)
	if interactive {
		model := tui.New(version, opts, check.Run)
		program := tea.NewProgram(model, tea.WithAltScreen())
		final, err := program.Run()
		if err != nil {
			return err
		}
		if m, ok := final.(*tui.Model); ok {
			if report := m.Report(); report != nil {
				if flagSave != "" {
					if err := writeReport(flagSave, report); err != nil {
						return err
					}
					fmt.Fprintln(os.Stderr, dimStyle.Render("report saved to ")+flagSave)
				}
				if report.Summary.Fail > 0 {
					exitCode = 1
				}
			}
		}
		return nil
	}

	progress := &progressPrinter{enabled: !flagJSON && isTerminal(os.Stderr)}
	report := check.Run(ctx, opts, progress.handle)
	progress.done()

	if flagJSON {
		if err := render.JSON(os.Stdout, report); err != nil {
			return err
		}
	} else {
		render.Plain(os.Stdout, report)
	}

	if flagSave != "" {
		if err := writeReport(flagSave, report); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, dimStyle.Render("report saved to ")+flagSave)
	}

	if report.Summary.Fail > 0 {
		exitCode = 1
	}
	return nil
}

func applyTraceFlags(opts *check.Options) error {
	if flagTrace && flagNoTrace {
		return fmt.Errorf("--trace and --no-trace cannot be combined")
	}
	if flagTrace {
		opts.Trace = true
	}
	if flagNoTrace {
		opts.Trace = false
	}
	return nil
}

func writeReport(path string, report *check.Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

type progressPrinter struct {
	enabled bool
	last    time.Time
	frame   int
}

var progressFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (p *progressPrinter) handle(ev check.Event) {
	if !p.enabled {
		return
	}
	switch ev.Type {
	case check.EventProgress:
		if time.Since(p.last) < 90*time.Millisecond && ev.Progress < 1 {
			return
		}
		p.last = time.Now()
		p.frame++
		label := ev.ID
		if ev.ID == "" {
			label = "uplink"
		}
		line := fmt.Sprintf("\r  %s %-11s %-52s",
			progressFrames[p.frame%len(progressFrames)],
			label,
			truncate(ev.Note, 52),
		)
		fmt.Fprint(os.Stderr, line)
	case check.EventResult:
		if ev.Result == nil {
			return
		}
		status := ev.Result.Status.Icon()
		fmt.Fprintf(os.Stderr, "\r  %s %-11s %s %-50s\n",
			status, ev.Result.ID, ev.Result.Status.Label(), truncate(ev.Result.Message, 50))
		p.last = time.Time{}
	case check.EventDone:
		fmt.Fprint(os.Stderr, "\r"+strings.Repeat(" ", 78)+"\r")
	}
}

func (p *progressPrinter) done() {
	if p.enabled {
		fmt.Fprint(os.Stderr, "\r"+strings.Repeat(" ", 78)+"\r")
	}
}

func truncate(s string, width int) string {
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	if width <= 1 {
		return string(runes[:width])
	}
	return string(runes[:width-1]) + "…"
}
