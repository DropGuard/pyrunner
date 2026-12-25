package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/spf13/cobra"

	apperrors "github.com/DropGuard/pyrunner/internal/errors"
)

var hidden bool

func newStartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "start",
		Short:   "Start the scheduler daemon",
		Aliases: []string{"daemon"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return startDaemonBinary()
		},
	}
	cmd.Flags().BoolVar(&hidden, "hidden", false, "Start hidden (no output)")
	return cmd
}

// startDaemonBinary finds and spawns the pyrunnerd binary as a background
// process. If a daemon is already running (Health responds), it leaves it
// alone and reports success — callers that need a fresh daemon (e.g. install
// after stopping the old one) should ensure the old daemon has exited before
// calling this.
func startDaemonBinary() error {
	if err := cfg.EnsureEnv(); err != nil {
		return fmt.Errorf("create directories: %w", err)
	}

	daemonPath, err := locateDaemonBinary()
	if err != nil {
		return err
	}

	return startDaemon(daemonPath)
}

func startDaemon(daemonPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	health, err := client.HealthContext(ctx)
	if err == nil {
		if health["status"] != "ok" {
			return fmt.Errorf("daemon is unhealthy")
		}
		if !hidden {
			printInfo("Daemon is already running")
		}
		return nil
	}
	var offline *apperrors.DaemonOfflineError
	if !errors.As(err, &offline) {
		return err
	}
	if !hidden {
		printInfo(fmt.Sprintf("Starting daemon: %s", daemonPath))
	}
	var exited chan error
	if !launchManaged(ctx, daemonPath) {
		cmd := exec.Command(daemonPath)
		cmd.SysProcAttr = getHideWindowAttr()
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start daemon: %w", err)
		}
		exited = make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
	}
	logPath := filepath.Join(cfg.PyrunnerDir, "daemon.log")
	for {
		probe, stop := context.WithTimeout(ctx, 500*time.Millisecond)
		data, err := client.HealthContext(probe)
		stop()
		if err == nil && data["status"] == "ok" {
			if !hidden {
				printSuccess("Daemon started")
			}
			return nil
		}
		select {
		case err := <-exited:
			return fmt.Errorf("daemon exited before becoming ready (%v). See %s", err, logPath)
		case <-ctx.Done():
			return fmt.Errorf("daemon did not become ready in 10s. See %s", logPath)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Use a transient user unit for the installed Linux daemon. XDG still owns
// login startup. Standalone builds and custom state directories stay isolated.
func launchManaged(ctx context.Context, daemonPath string) bool {
	if runtime.GOOS != "linux" || filepath.Dir(daemonPath) != cfg.BinDir || os.Getenv("PYRUNNER_DIR") != "" || os.Getenv("PYRUNNER_DB_PATH") != "" {
		return false
	}
	runner, err := exec.LookPath("systemd-run")
	if err != nil {
		return false
	}
	args := []string{"--user", "--quiet", "--collect", "--unit=pyrunner-session.service", "--service-type=exec",
		"--property=Restart=on-failure", "--property=RestartSec=3s",
		"--property=StartLimitIntervalSec=60s", "--property=StartLimitBurst=4",
		"--property=KillMode=mixed",
		"--setenv=PATH"}
	for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "TZ"} {
		if _, ok := os.LookupEnv(key); ok {
			args = append(args, "--setenv="+key)
		}
	}
	args = append(args, daemonPath)
	if output, err := exec.CommandContext(ctx, runner, args...).CombinedOutput(); err != nil {
		if !hidden {
			printWarn(fmt.Sprintf("User service unavailable (%s). Starting directly.", output))
		}
		return false
	}
	return true
}

func locateDaemonBinary() (string, error) {
	execPath, err := os.Executable()
	if err != nil {
		return "", err
	}
	ext := filepath.Ext(execPath)
	candidate := filepath.Join(filepath.Dir(execPath), "pyrunnerd"+ext)
	if _, err := os.Stat(candidate); err == nil {
		return candidate, nil
	}
	return "", fmt.Errorf("pyrunnerd%s not found next to %s", ext, execPath)
}
