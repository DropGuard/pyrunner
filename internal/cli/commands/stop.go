package commands

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	apperrors "github.com/DropGuard/pyrunner/internal/errors"
	"github.com/DropGuard/pyrunner/internal/singleton"
	"github.com/spf13/cobra"
)

func newStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the scheduler daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := stopDaemon(false); err != nil {
				return err
			}
			printSuccess("Daemon stopped")
			return nil
		},
	}
}

// The socket closes before child cleanup and database writes have finished.
// Wait for the singleton lock before replacing binaries or removing state.
func stopDaemon(allowOffline bool) error {
	err := client.Shutdown()
	var offline *apperrors.DaemonOfflineError
	if err != nil && !(allowOffline && errors.As(err, &offline)) {
		return err
	}
	err = withRetry(func() error {
		lock, err := singleton.Acquire(filepath.Join(cfg.PyrunnerDir, "daemon.lock"))
		if err != nil {
			return err
		}
		lock.Release()
		return nil
	}, 15*time.Second, 100*time.Millisecond)
	if err != nil {
		return fmt.Errorf("wait for daemon shutdown: %w", err)
	}
	return nil
}
