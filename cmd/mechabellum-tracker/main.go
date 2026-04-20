package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/chrisbattarbeee/mechabellum-tracker/internal/tracker"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usageError("")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	switch args[0] {
	case "watch":
		return runWatch(ctx, args[1:])
	case "export":
		return runExport(ctx, args[1:])
	case "report":
		return runReport(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown command %q", args[0]))
	}
}

func runWatch(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("watch", flag.ContinueOnError)
	config := tracker.Config{}
	flags.StringVar(&config.InstallDir, "install-dir", tracker.DefaultInstallDir, "Mechabellum install directory")
	flags.StringVar(&config.DBPath, "db", tracker.DefaultDBPath, "SQLite database path")
	flags.StringVar(&config.ExportDir, "export-dir", tracker.DefaultExportDir, "CSV export directory")
	flags.StringVar(&config.LogPath, "log-file", tracker.DefaultLogPath, "watch log file path")
	flags.StringVar(&config.OverlayMode, "overlay", "", "optional live overlay mode")
	flags.StringVar(&config.BrowserCommand, "browser-command", "", "browser command for hypr-browser overlay mode")
	flags.IntVar(&config.OverlayPort, "overlay-port", 17373, "preferred local HTTP port for the overlay")
	if err := flags.Parse(args); err != nil {
		return err
	}

	service, err := tracker.NewService(ctx, config)
	if err != nil {
		return err
	}
	defer service.Close()

	return service.Watch(ctx)
}

func runExport(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	config := tracker.Config{}
	flags.StringVar(&config.InstallDir, "install-dir", tracker.DefaultInstallDir, "Mechabellum install directory")
	flags.StringVar(&config.DBPath, "db", tracker.DefaultDBPath, "SQLite database path")
	flags.StringVar(&config.ExportDir, "export-dir", tracker.DefaultExportDir, "CSV export directory")
	if err := flags.Parse(args); err != nil {
		return err
	}

	service, err := tracker.NewService(ctx, config)
	if err != nil {
		return err
	}
	defer service.Close()

	return service.Export(ctx)
}

func runReport(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing report subcommand")
	}

	switch args[0] {
	case "summary":
		return runReportSummary(ctx, args[1:])
	case "opponent":
		return runReportOpponent(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown report subcommand %q", args[0]))
	}
}

func runReportSummary(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("report summary", flag.ContinueOnError)
	config := tracker.Config{}
	mode := flags.String("mode", "", "optional match mode filter")
	flags.StringVar(&config.DBPath, "db", tracker.DefaultDBPath, "SQLite database path")
	if err := flags.Parse(args); err != nil {
		return err
	}

	service, err := tracker.NewService(ctx, config)
	if err != nil {
		return err
	}
	defer service.Close()

	report, err := service.SummaryReport(ctx, *mode)
	if err != nil {
		return err
	}
	fmt.Println(report)
	return nil
}

func runReportOpponent(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("report opponent", flag.ContinueOnError)
	config := tracker.Config{}
	nameOrID := flags.String("name-or-id", "", "opponent display name or user id")
	mode := flags.String("mode", "", "optional match mode filter")
	flags.StringVar(&config.DBPath, "db", tracker.DefaultDBPath, "SQLite database path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *nameOrID == "" {
		return usageError("report opponent requires --name-or-id")
	}

	service, err := tracker.NewService(ctx, config)
	if err != nil {
		return err
	}
	defer service.Close()

	report, err := service.OpponentReport(ctx, *nameOrID, *mode)
	if err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("no opponent matches found for %q", *nameOrID)
		}
		return err
	}
	fmt.Println(report)
	return nil
}

func usageError(message string) error {
	lines := []string{}
	if message != "" {
		lines = append(lines, message, "")
	}
	lines = append(lines,
		"usage:",
		"  mechabellum-tracker watch [--install-dir] [--db] [--export-dir] [--log-file] [--overlay hypr-browser] [--browser-command] [--overlay-port]",
		"  mechabellum-tracker export [--db] [--export-dir]",
		"  mechabellum-tracker report summary [--db] [--mode]",
		"  mechabellum-tracker report opponent --name-or-id <value> [--db] [--mode]",
	)
	return fmt.Errorf("%s", strings.Join(lines, "\n"))
}
