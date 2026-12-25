package daemon

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunBlockBoundaries(t *testing.T) {
	const header = logMarker + " | Type: Scheduled | Time: 2026-12-24T12:00:00+08:00\n" + logRule + "\n"
	legacy := header + "legacy output\nRun ID: 1\n"
	interrupted := header + "Run ID: 1 | Scheduled: 2026-12-24T12:00:00+08:00 | Delay: 0.3s\nfirst\npartial"
	latest := header + "Run ID: 10\nRun ID: 2\nlast\n"
	log := legacy + "\n" + interrupted + "\n" + latest
	require.Equal(t, interrupted, extractRunBlock(log, 1))
	require.Equal(t, latest, extractRunBlock(log, 10))
	require.Empty(t, extractRunBlock(log, 2))
	require.Empty(t, extractRunBlock(latest, 1))
	require.Equal(t, latest, extractLastBlock(log))
	require.Equal(t, "first\npartial", tailLog(extractRunBlock(log, 1), 2))
}
