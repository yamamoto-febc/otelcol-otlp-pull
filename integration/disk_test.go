//go:build integration || experiment

package integration

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func storageBytes(t *testing.T, dir string) int64 {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var bytes int64
	for _, entry := range entries {
		info, err := entry.Info()
		require.NoError(t, err)
		bytes += info.Size()
	}
	return bytes
}
