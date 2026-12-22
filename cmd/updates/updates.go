package updates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/urfave/cli/v3"
	"jb.favre/mikrotik-fleet-autopilot/common/core"
	"jb.favre/mikrotik-fleet-autopilot/common/discover"
	"jb.favre/mikrotik-fleet-autopilot/common/display"
	"jb.favre/mikrotik-fleet-autopilot/common/ssh"
)

// UpdatesConfig holds all updates configuration options
type UpdatesConfig struct {
	UpdatesApply       bool
	ConnectedTo        string
	Debug              bool
	MaxConcurrentHosts int
	PreferLiveMode     bool
}

// ErrCannotCheckUpdates is returned when the update status cannot be determined,
// either because the SSH connection failed or because the router cannot contact
// the update server (e.g., it has no internet access). Callers should treat this
// as an unknown outcome, not a hard failure.
var ErrCannotCheckUpdates = errors.New("cannot check for updates")

// UpdatesDependencies holds injectable dependencies for testing
type UpdatesDependencies struct {
	SSHConnectionFactory func(context.Context, string) (ssh.RunnerInterface, error)
	ReconnectDelay       time.Duration
	DiscoverTopology     func(context.Context, []string, discover.Config, discover.Dependencies) (*discover.Topology, error)
	BuildUpgradePlan     func(*discover.Topology, string) (*discover.UpgradePlan, error)
}

var runSingleHostUpdate = updates

var Command = []*cli.Command{
	{
		Name:  "updates",
		Usage: "Manages MikroTik router updates",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "updates-apply",
				Value: false,
				Usage: "Update router packages to the latest version available",
			},
			&cli.StringFlag{
				Name:  "connected-to",
				Usage: "Defer the path from this device identity to its planner root (requires --updates-apply)",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.IsSet("connected-to") && !cmd.Bool("updates-apply") {
				return fmt.Errorf("--connected-to requires --updates-apply")
			}
			coreCfg, err := core.GetConfig(ctx)
			if err != nil {
				return err
			}

			// Build updates configuration from CLI flags
			updatesCfg := UpdatesConfig{
				UpdatesApply:       cmd.Bool("updates-apply"),
				ConnectedTo:        cmd.String("connected-to"),
				Debug:              coreCfg.Debug,
				MaxConcurrentHosts: coreCfg.EffectiveMaxConcurrent,
				PreferLiveMode:     coreCfg.PreferLiveMode,
			}

			// Build dependencies
			deps := UpdatesDependencies{
				SSHConnectionFactory: ssh.CreateConnection,
				ReconnectDelay:       10 * time.Second,
				DiscoverTopology:     discover.Build,
				BuildUpgradePlan:     discover.BuildUpgradePlan,
			}
			return runUpdatesAction(ctx, coreCfg, updatesCfg, deps, os.Stdout)
		},
	},
}

func runUpdatesAction(ctx context.Context, coreCfg *core.Config, updatesCfg UpdatesConfig, deps UpdatesDependencies, out io.Writer) error {
	if !updatesCfg.UpdatesApply {
		if updatesCfg.ConnectedTo != "" {
			return fmt.Errorf("--connected-to requires --updates-apply")
		}
		return runUpdatesForHosts(ctx, coreCfg.Hosts, updatesCfg, deps, out)
	}

	waves, err := buildUpdateWavesForApply(ctx, coreCfg, updatesCfg.ConnectedTo, deps)
	if err != nil {
		return err
	}

	return runUpdatesForWaves(ctx, waves, updatesCfg, deps, out)
}

func withDefaultUpdatesDependencies(deps UpdatesDependencies) UpdatesDependencies {
	if deps.SSHConnectionFactory == nil {
		deps.SSHConnectionFactory = ssh.CreateConnection
	}
	if deps.ReconnectDelay <= 0 {
		deps.ReconnectDelay = 10 * time.Second
	}
	if deps.DiscoverTopology == nil {
		deps.DiscoverTopology = discover.Build
	}
	if deps.BuildUpgradePlan == nil {
		deps.BuildUpgradePlan = discover.BuildUpgradePlan
	}
	return deps
}

func buildUpdateWavesForApply(ctx context.Context, cfg *core.Config, connectedTo string, deps UpdatesDependencies) ([][]string, error) {
	deps = withDefaultUpdatesDependencies(deps)

	topo, err := deps.DiscoverTopology(ctx, cfg.Hosts, discover.Config{
		UseMNDP:     cfg.UseMNDP,
		Interface:   cfg.Interface,
		MNDPTimeout: cfg.MNDPTimeout,
	}, discover.Dependencies{
		CreateSSHConnection: deps.SSHConnectionFactory,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build topology for update planning: %w", err)
	}

	plan, err := deps.BuildUpgradePlan(topo, connectedTo)
	if err != nil {
		return nil, fmt.Errorf("failed to build update execution plan: %w", err)
	}

	waves := make([][]string, 0, len(plan.Waves))
	for _, wave := range plan.Waves {
		if len(wave.Devices) == 0 {
			continue
		}
		devices := make([]string, len(wave.Devices))
		copy(devices, wave.Devices)
		waves = append(waves, devices)
	}

	return waves, nil
}

func runUpdatesForHosts(ctx context.Context, hosts []string, cfg UpdatesConfig, deps UpdatesDependencies, out io.Writer) error {
	deps = withDefaultUpdatesDependencies(deps)
	disp := display.New(out, hosts, display.InitOptions{
		Debug:          cfg.Debug,
		PreferLiveMode: cfg.PreferLiveMode,
		Concurrent:     cfg.MaxConcurrentHosts > 1,
	})
	core.SetLiveLogWriter(disp.LogWriter())

	// errs is indexed by host position so results are collected in host-list
	// order regardless of goroutine completion order.
	errs := make([]error, len(hosts))
	var wg sync.WaitGroup

	processHost := func(i int, host string) {
		line := disp.Line(i)
		displayStepCallback := display.NewStepCallback(line)
		osStatus, boardStatus, err := runSingleHostUpdate(ctx, host, cfg, deps, displayStepCallback)
		switch {
		case errors.Is(err, ssh.ErrConnectionFailed), errors.Is(err, ErrCannotCheckUpdates):
			line.CompleteStep("❓")
			line.Finish("❓", err.Error())
		case err != nil:
			line.CompleteStep("❌")
			line.Finish("❌", err.Error())
			errs[i] = err
		case osStatus == nil:
			line.Finish("❓", "update applied, status unverified")
		default:
			emoji, msg := formatUpdateResult(osStatus, boardStatus)
			line.Finish(emoji, msg)
		}
	}

	sem := make(chan struct{}, cfg.MaxConcurrentHosts)
	var ctxErr error
loop:
	for i, host := range hosts {
		if cfg.MaxConcurrentHosts <= 1 {
			processHost(i, host)
		} else {
			wg.Add(1)
			select {
			case sem <- struct{}{}:
				go func(idx int, h string) {
					defer wg.Done()
					defer func() { <-sem }()
					processHost(idx, h)
				}(i, host)
			case <-ctx.Done():
				wg.Done()
				ctxErr = ctx.Err()
				break loop
			}
		}
	}
	wg.Wait()
	result := errors.Join(append(errs, ctxErr)...)
	disp.Stop()
	core.SetLiveLogWriter(nil)
	return result
}

func runUpdatesForWaves(ctx context.Context, waves [][]string, cfg UpdatesConfig, deps UpdatesDependencies, out io.Writer) error {
	deps = withDefaultUpdatesDependencies(deps)

	hosts := make([]string, 0)
	for _, wave := range waves {
		hosts = append(hosts, wave...)
	}

	disp := display.New(out, hosts, display.InitOptions{
		Debug:          cfg.Debug,
		PreferLiveMode: cfg.PreferLiveMode,
		Concurrent:     cfg.MaxConcurrentHosts > 1,
	})
	core.SetLiveLogWriter(disp.LogWriter())

	hostIdx := make(map[string]int, len(hosts))
	for i, host := range hosts {
		hostIdx[host] = i
	}

	errs := make([]error, len(hosts))
	for _, wave := range waves {
		if err := runSingleWave(ctx, wave, cfg, deps, disp, hostIdx, errs); err != nil {
			disp.Stop()
			core.SetLiveLogWriter(nil)
			return errors.Join(append(errs, err)...)
		}
	}

	result := errors.Join(errs...)
	disp.Stop()
	core.SetLiveLogWriter(nil)
	return result
}

func runSingleWave(ctx context.Context, wave []string, cfg UpdatesConfig, deps UpdatesDependencies, disp *display.LiveDisplay, hostIdx map[string]int, errs []error) error {
	processHost := func(host string) {
		i := hostIdx[host]
		line := disp.Line(i)
		displayStepCallback := display.NewStepCallback(line)
		osStatus, boardStatus, err := runSingleHostUpdate(ctx, host, cfg, deps, displayStepCallback)
		switch {
		case errors.Is(err, ssh.ErrConnectionFailed), errors.Is(err, ErrCannotCheckUpdates):
			line.CompleteStep("❓")
			line.Finish("❓", err.Error())
		case err != nil:
			line.CompleteStep("❌")
			line.Finish("❌", err.Error())
			errs[i] = err
		case osStatus == nil:
			line.Finish("❓", "update applied, status unverified")
		default:
			emoji, msg := formatUpdateResult(osStatus, boardStatus)
			line.Finish(emoji, msg)
		}
	}

	if cfg.MaxConcurrentHosts <= 1 {
		for _, host := range wave {
			if err := ctx.Err(); err != nil {
				return err
			}
			processHost(host)
		}
		return nil
	}

	sem := make(chan struct{}, cfg.MaxConcurrentHosts)
	var wg sync.WaitGroup
	var ctxErr error
loop:
	for _, host := range wave {
		wg.Add(1)
		select {
		case sem <- struct{}{}:
			go func(h string) {
				defer wg.Done()
				defer func() { <-sem }()
				processHost(h)
			}(host)
		case <-ctx.Done():
			wg.Done()
			ctxErr = ctx.Err()
			break loop
		}
	}
	wg.Wait()
	return ctxErr
}

type UpdateStatus struct {
	Installed string
	Available string
}

// Updates is a public wrapper that applies updates to a single host
// This function is intended to be called from other subcommands like enroll
func Updates(ctx context.Context, host string) error {
	cfg := UpdatesConfig{
		UpdatesApply: true,
	}
	deps := UpdatesDependencies{
		SSHConnectionFactory: ssh.CreateConnection,
		ReconnectDelay:       10 * time.Second,
	}
	_, _, err := updates(ctx, host, cfg, deps, nil) // statuses intentionally discarded; caller (enroll) manages output
	return err
}

func updates(ctx context.Context, host string, cfg UpdatesConfig, deps UpdatesDependencies, displayStepCallback display.StepCallback) (*UpdateStatus, *UpdateStatus, error) {
	// Internal helper function to manage display updates if a callback is provided, or do nothing if not.
	reportStep := func(icon, msg string) {
		if displayStepCallback != nil {
			displayStepCallback(icon, msg)
		}
	}

	// Check if context is already cancelled
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("context cancelled: %w", err)
	}

	slog.Debug("subcommand apply-updates flag", "value", cfg.UpdatesApply)

	// Step 1: Establish SSH connection
	reportStep("⏳", "Connecting to router…")
	slog.Info("Initializing SSH connection")
	conn, err := deps.SSHConnectionFactory(ctx, host)
	if err != nil {
		if errors.Is(err, ssh.ErrConnectionFailed) {
			slog.Warn("cannot connect to router", "host", host, "error", err)
			return nil, nil, err
		}
		slog.Error("failed to create SSH connection", "host", host, "error", err)
		return nil, nil, fmt.Errorf("failed to create SSH connection: %w", err)
	}
	reportStep("✅", "Connected")
	defer func() {
		_ = conn.Close()
	}()
	slog.Debug("SSH connection created", "host", host)

	// Step 2: Check current status
	reportStep("⏳", "Checking current update status…")
	slog.Info("Checking current update status")
	osStatus, boardStatus, err := checkCurrentStatus(conn)
	if err != nil {
		return nil, nil, err
	}
	reportStep("✅", "Checked update status")

	// Step 3: Apply updates if requested and needed
	if !cfg.UpdatesApply {
		// Only checking updates, not applying
		slog.Info("Updates apply not requested, skipping update application")
		return osStatus, boardStatus, nil
	}

	// Track the final statuses to return to the caller
	finalOsStatus := osStatus
	finalBoardStatus := boardStatus

	osUpToDate := osStatus.Installed == osStatus.Available
	boardUpToDate := boardStatus == nil || boardStatus.Installed == boardStatus.Available

	// Step 4: Manage RouterOS update
	if !osUpToDate {
		reportStep("⏳", "Applying RouterOS update…")
		slog.Info("Applying RouterOS updates")
		newOsStatus, newBoardStatus, err := applyComponentUpdate(conn, ctx, host, "RouterOS", "/system/package/update/install", false, deps)
		if err != nil {
			return nil, nil, err
		}
		reportStep("✅", "Applied RouterOS update")

		finalOsStatus = newOsStatus
		if newBoardStatus != nil {
			finalBoardStatus = newBoardStatus
		}
		reportStep("⏳", "Waiting for router to come back up…")
		slog.Debug("reconnecting after RouterOS update to re-check RouterBoard status", "host", host)
		// Wait for router to come back up
		// Before attempting to reconnect, close the existing SSH connection (if any)
		if conn != nil {
			if cerr := conn.Close(); cerr != nil {
				slog.Debug("failed to close previous SSH connection before reconnection", "host", host, "error", cerr)
			}
			conn = nil
		}
		// Reconnection loop
		const maxReconnectAttempts = 30
		var reconnected bool
		for attempt := 1; attempt <= maxReconnectAttempts; attempt++ {
			if err := ctx.Err(); err != nil {
				return nil, nil, fmt.Errorf("context cancelled during reconnection: %w", err)
			}
			newConn, err := deps.SSHConnectionFactory(ctx, host)
			if err != nil {
				// Log error but do not overwrite display
				slog.Error("failed to dial", "address", host, "error", err, "attempt", attempt, "maxAttempts", maxReconnectAttempts)
				// Wait before next attempt, but allow context cancellation to interrupt the wait.
				select {
				case <-ctx.Done():
					return nil, nil, fmt.Errorf("context cancelled during reconnection wait: %w", ctx.Err())
				case <-time.After(deps.ReconnectDelay):
				}
				continue
			}
			conn = newConn
			reconnected = true
			reportStep("✅", "Applied RouterOS update and reconnected")
			break
		}
		if !reconnected {
			return nil, nil, fmt.Errorf("failed to reconnect to %s after %d attempts", host, maxReconnectAttempts)
		}

		if boardStatus != nil {

			slog.Info("Re-checking RouterBoard status after RouterOS update")
			reportStep("⏳", "Checking RouterBoard status…")
			recheckBoardStatus, recheckErr := getUpdateStatus(
				conn,
				"/system/routerboard/print",
				"RouterBoard",
				regexp.MustCompile(`.*current-firmware: (\S+)`),
				regexp.MustCompile(`.*upgrade-firmware: (\S+)`),
				true,
			)
			if recheckErr != nil {
				slog.Warn("failed to re-check RouterBoard status after RouterOS update", "error", recheckErr)
			} else if recheckBoardStatus != nil {
				boardStatus = recheckBoardStatus
				finalBoardStatus = recheckBoardStatus
				boardUpToDate = boardStatus.Installed == boardStatus.Available
				slog.Info("RouterBoard status after RouterOS update",
					"current", boardStatus.Installed,
					"upgrade", boardStatus.Available,
					"upToDate", boardUpToDate)
			}
			reportStep("✅", "Checked RouterBoard status")
		}
	}

	// Step 5: Manage RouterBoard update if needed (only for physical routers)
	if !boardUpToDate && boardStatus != nil {
		reportStep("⏳", "Applying RouterBoard update…")
		slog.Info("Applying RouterBoard updates")
		newOsStatus, newBoardStatus, err := applyComponentUpdate(conn, ctx, host, "RouterBoard", "/system/reboot", true, deps)
		if err != nil {
			return nil, nil, err
		}
		reportStep("✅", "Applied RouterBoard update")
		reportStep("⏳", "Waiting for router to come back up…")
		finalOsStatus = newOsStatus
		finalBoardStatus = newBoardStatus
	}

	reportStep("⏳", "Checking final update status…")
	if finalOsStatus == nil {
		slog.Warn("post-update status check failed, update outcome unverified", "host", host)
		reportStep("❓", "Update applied, status unverified")
		return nil, nil, nil
	}

	return finalOsStatus, finalBoardStatus, nil
}

// checkCurrentStatus retrieves the current RouterOS and RouterBoard status.
// If the router is reachable via SSH but cannot contact the update server,
// the returned error wraps ErrCannotCheckUpdates.
func checkCurrentStatus(conn ssh.RunnerInterface) (*UpdateStatus, *UpdateStatus, error) {
	slog.Info("Checking RouterOS update status")
	osStatus, err := getUpdateStatus(
		conn,
		"/system/package/update/check-for-updates",
		"RouterOS",
		regexp.MustCompile(`.*installed-version: (\S+)`),
		regexp.MustCompile(`.*latest-version: (\S+)`),
		false,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCannotCheckUpdates, err)
	}
	slog.Debug("RouterOS status", "value", osStatus)
	if osStatus.Installed == osStatus.Available {
		slog.Info("RouterOS already up to date", "version", osStatus.Installed)
	} else {
		slog.Info("RouterOS update available", "from", osStatus.Installed, "to", osStatus.Available)
	}

	slog.Info("Checking RouterBoard update status")
	boardStatus, err := getUpdateStatus(
		conn,
		"/system/routerboard/print",
		"RouterBoard",
		regexp.MustCompile(`.*current-firmware: (\S+)`),
		regexp.MustCompile(`.*upgrade-firmware: (\S+)`),
		true,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCannotCheckUpdates, err)
	}

	if boardStatus == nil {
		slog.Info("RouterBoard not present (virtualized RouterOS)")
	} else {
		slog.Debug("RouterBoard status", "value", boardStatus)
		if boardStatus.Installed == boardStatus.Available {
			slog.Info("RouterBoard already up to date", "version", boardStatus.Installed)
		} else {
			slog.Info("RouterBoard update available", "from", boardStatus.Installed, "to", boardStatus.Available)
		}
	}

	return osStatus, boardStatus, nil
}

// applyComponentUpdate applies an update to RouterOS or RouterBoard and returns the resulting statuses
func applyComponentUpdate(conn ssh.RunnerInterface, ctx context.Context, host, component, updateCmd string, checkBoth bool, deps UpdatesDependencies) (*UpdateStatus, *UpdateStatus, error) {
	slog.Info("component update needed, applying updates", "component", component)
	slog.Debug("applying component updates", "component", component, "host", host)

	msgPrefix := "Update applied on router"
	if component == "RouterBoard" {
		msgPrefix = "RouterBoard update applied on router"
	}
	newConn, err := applyUpdate(conn, ctx, host, updateCmd, msgPrefix+" "+host, deps)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = newConn.Close()
	}()

	// Check status after upgrade
	osStatus, osStatusErr := getUpdateStatus(
		newConn,
		"/system/package/update/check-for-updates",
		"RouterOS",
		regexp.MustCompile(`.*installed-version: (\S+)`),
		regexp.MustCompile(`.*latest-version: (\S+)`),
		false,
	)

	if !checkBoth {
		// RouterOS only update
		if osStatusErr != nil {
			slog.Warn("failed to check RouterOS status after update", "error", osStatusErr)
			// Post-update check errors are non-fatal - the update itself succeeded
			return nil, nil, nil
		}
		// Post-update check errors are non-fatal - the update itself succeeded
		return osStatus, nil, nil
	}

	// RouterBoard update - check both OS and Board
	boardStatus, boardStatusErr := getUpdateStatus(
		newConn,
		"/system/routerboard/print",
		"RouterBoard",
		regexp.MustCompile(`.*current-firmware: (\S+)`),
		regexp.MustCompile(`.*upgrade-firmware: (\S+)`),
		true,
	)

	if osStatusErr == nil && boardStatusErr == nil {
		return osStatus, boardStatus, nil
	}
	if osStatusErr != nil {
		slog.Warn("failed to check RouterOS status after update", "error", osStatusErr)
	}
	if boardStatusErr != nil {
		slog.Warn("failed to check RouterBoard status after update", "error", boardStatusErr)
	}

	// Post-update check errors are non-fatal - the update itself succeeded
	return nil, nil, nil
}

// formatUpdateResult returns the overall status emoji and a human-readable message
// describing the update result. The hostname is not included; the caller (via display) handles it.
func formatUpdateResult(osStatus *UpdateStatus, boardStatus *UpdateStatus) (string, string) {
	osUpToDate := osStatus.Installed == osStatus.Available
	if boardStatus == nil {
		// Virtualized router or RouterOS-only update
		if osUpToDate {
			return "✅", fmt.Sprintf("is up-to-date (RouterOS: %s)", osStatus.Installed)
		}
		return "⚠️", fmt.Sprintf("upgrade available (RouterOS: %s → %s)", osStatus.Installed, osStatus.Available)
	}

	// Physical router with RouterBoard
	boardUpToDate := boardStatus.Installed == boardStatus.Available
	if osUpToDate && boardUpToDate {
		return "✅", fmt.Sprintf("is up-to-date (RouterOS: %s, RouterBoard: %s)", osStatus.Installed, boardStatus.Installed)
	}

	var boardUpgrade string
	if boardUpToDate {
		if osUpToDate {
			boardUpgrade = boardStatus.Installed
		} else {
			boardUpgrade = fmt.Sprintf("%s → pending", boardStatus.Installed)
		}
	} else {
		boardUpgrade = fmt.Sprintf("%s → %s", boardStatus.Installed, boardStatus.Available)
	}
	return "⚠️", fmt.Sprintf("upgrade available (RouterOS: %s → %s, RouterBoard: %s)", osStatus.Installed, osStatus.Available, boardUpgrade)
}

// Generic update status fetcher for RouterOS and RouterBoard
func getUpdateStatus(conn ssh.RunnerInterface, sshCmd string, subSystem string, installedRe *regexp.Regexp, availableRe *regexp.Regexp, skipIfNoRouterBoard bool) (*UpdateStatus, error) {
	slog.Debug("executing command", "command", sshCmd)
	result, err := conn.Run(sshCmd)
	if err != nil {
		return nil, fmt.Errorf("failed to run SSH command: %w", err)
	}

	// Check if the output contains an ERROR status
	if matched, _ := regexp.MatchString(`(?m)^\s*status:\s*ERROR`, result); matched {
		// Extract the error message from the last status line
		statusRe := regexp.MustCompile(`(?m)^\s*status:\s*(.+?)[\r\n]*$`)
		allMatches := statusRe.FindAllStringSubmatch(result, -1)
		if len(allMatches) > 0 {
			lastMatch := allMatches[len(allMatches)-1]
			if len(lastMatch) >= 2 {
				return nil, fmt.Errorf("%s check failed: %s", subSystem, lastMatch[1])
			}
		}
		return nil, fmt.Errorf("%s check failed with ERROR status", subSystem)
	}

	if skipIfNoRouterBoard {
		if matched, _ := regexp.MatchString(`(?m)^\s*routerboard:\s*no`, result); matched {
			return nil, nil
		}
	}

	installedMatches := installedRe.FindStringSubmatch(result)
	if len(installedMatches) < 2 {
		return nil, fmt.Errorf("failed to parse installed version: %s version not found in output", subSystem)
	}

	availableMatches := availableRe.FindStringSubmatch(result)
	if len(availableMatches) < 2 {
		return nil, fmt.Errorf("failed to parse available version: %s version not found in output", subSystem)
	}

	return &UpdateStatus{Installed: installedMatches[1], Available: availableMatches[1]}, nil
}

// Generic function to apply updates and wait for router to come back
func applyUpdate(conn ssh.RunnerInterface, ctx context.Context, host string, updateCmd string, waitMsg string, deps UpdatesDependencies) (ssh.RunnerInterface, error) {
	_, err := conn.Run(updateCmd)
	if err != nil {
		return nil, fmt.Errorf("failed to run SSH command: %w", err)
	}
	_ = conn.Close()
	slog.Info(waitMsg)

	var newConn ssh.RunnerInterface
	for {
		// Check if context was cancelled during reconnection
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("context cancelled during reconnection: %w", err)
		}

		slog.Info("Waiting for router to come back up", "host", host)
		time.Sleep(deps.ReconnectDelay)

		newConn, err = deps.SSHConnectionFactory(ctx, host)
		if err != nil {
			continue
		}
		break
	}
	return newConn, nil
}
