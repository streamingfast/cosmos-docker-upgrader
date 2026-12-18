package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/streamingfast/cosmos-docker-upgrader/internal/upgrader"

	"github.com/spf13/cobra"
	"github.com/streamingfast/cli"
	"github.com/streamingfast/logging"
	"go.uber.org/zap"
)

// version is injected by sfreleaser via `-X main.version=...`. Commit and date
// are not injected, cli.GetDisplayVersion reads them from the VCS info Go stamps
// in the binary.
var version = "dev"

var zlog, _ = logging.PackageLogger("upgrader", "github.com/streamingfast/cosmos-docker-upgrader/cmd/cosmos-docker-upgrader")

func main() {
	instantiateLoggers()

	config := upgrader.Config{}
	var rpcURL string

	rootCmd := &cobra.Command{
		Use:     "cosmos-docker-upgrader <ChainFolder> <DataFolder>",
		Short:   "Cosmos Docker Upgrader - Watches for upgrade-info.json and manages Docker Compose upgrades",
		Version: cli.GetDisplayVersion(version),
		Long: `Cosmos Docker Upgrader watches for upgrade-info.json files in a data directory
and automatically manages Docker Compose upgrades for Cosmos chains.

Parameters:
  <ChainFolder>: Directory containing docker-compose.yml and docker-compose.yml-next files
  <DataFolder>:  Directory to watch for upgrade-info.json file appearances

Both folders are watched. The upgrade runs when docker-compose.yml-next and
upgrade-info.json are both present, in whichever order they appear. After a
successful upgrade, upgrade-info.json is kept (the new binary reads it at boot) and
the applied plan is recorded in upgrade-info.json-applied so it never fires again.
With --rpc-url, the file is renamed once the node is past the plan height.

A status line is logged at startup, on every state change and on a heartbeat
(see --status-interval). Set DLOG=upgrader=debug for verbose file event logging.`,
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			config.ChainFolder = args[0]
			config.DataFolder = args[1]
			if rpcURL != "" {
				config.HeightSource = upgrader.NewCometRPC(rpcURL)
			}

			return run(cmd.Context(), config, rpcURL)
		},
	}

	flags := rootCmd.Flags()
	flags.DurationVar(&config.StatusInterval, "status-interval", time.Hour, "How often to log a status line, 0 disables the heartbeat")
	flags.DurationVar(&config.PollInterval, "poll-interval", 30*time.Second, "How often to re-check both folders in case a filesystem event was missed, 0 disables polling")
	flags.DurationVar(&config.RetryInterval, "retry-interval", 5*time.Minute, "How long to wait before retrying a failed upgrade, restaging docker-compose.yml-next retries immediately")
	flags.StringVar(&rpcURL, "rpc-url", "", "CometBFT RPC of the node (e.g. http://localhost:26657), used to clear upgrade-info.json once the node committed past the plan height, empty disables the check")
	flags.BoolVar(&config.PrePull, "pre-pull", true, "Pull the images of docker-compose.yml-next as soon as it is staged (failures retried at every heartbeat) and again before stopping the chain, so a missing image aborts the upgrade with the chain still running")
	flags.BoolVar(&config.RestartPreviousOnFailure, "restart-previous-on-failure", false, "When the upgraded containers fail to start, start the previous ones again after rolling back the compose files. Only safe if the previous binary cannot run past the upgrade height")
	flags.DurationVar(&config.DebounceDelay, "debounce-delay", 500*time.Millisecond, "How long to wait after a filesystem event before acting, to let the file be fully written")

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// instantiateLoggers sets up logging before anything else runs. The format is
// read from the environment rather than a flag so it is settled before cobra
// parses anything, which also makes it settable from the systemd instance env
// file.
//
// The format is pinned explicitly because the library otherwise picks JSON when
// it detects a container, and this tool is meant to be tailed from a log file.
func instantiateLoggers() {
	// INFO by default so the status lines are always visible, DLOG still takes
	// precedence for turning individual loggers up or down.
	options := []logging.InstantiateOption{logging.WithDefaultLevel(zap.InfoLevel)}

	if strings.EqualFold(os.Getenv("LOG_FORMAT"), "json") {
		options = append(options, logging.WithProductionLogger())
	} else {
		options = append(options,
			logging.WithProductionDetector(func() bool { return false }),
			logging.WithConsoleToStdout(),
		)
	}

	logging.InstantiateLoggers(options...)
}

func run(ctx context.Context, config upgrader.Config, rpcURL string) error {
	zlog.Info("starting cosmos-docker-upgrader",
		zap.String("version", cli.GetDisplayVersion(version)),
		zap.String("chain_folder", config.ChainFolder),
		zap.String("data_folder", config.DataFolder),
		zap.Duration("status_interval", config.StatusInterval),
		zap.Duration("poll_interval", config.PollInterval),
		zap.Duration("retry_interval", config.RetryInterval),
		zap.Bool("stale_signal_check", config.HeightSource != nil),
		zap.String("rpc_url", rpcURL),
		zap.Bool("pre_pull", config.PrePull),
		zap.Bool("restart_previous_on_failure", config.RestartPreviousOnFailure),
	)

	return upgrader.New(config, upgrader.ExecRunner{}).Run(ctx)
}
