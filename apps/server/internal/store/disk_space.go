package store

import (
	"errors"
	"fmt"
)

// errDiskSpaceCheckUnavailable lets platforms without a standard-library
// filesystem statistics API skip the advisory preflight instead of failing.
var errDiskSpaceCheckUnavailable = errors.New("disk space preflight is unavailable on this platform")

// checkBackupDiskSpace compares the free bytes available on the backup target
// with the logical database size. Negative sizes are treated as zero.
func checkBackupDiskSpace(available uint64, databaseBytes int64) error {
	if databaseBytes > 0 && uint64(databaseBytes) > available {
		return fmt.Errorf(
			"Insufficient disk space for a pre-migration backup: available %d bytes, required %d bytes",
			available, databaseBytes,
		)
	}
	return nil
}

func ensureBackupDiskSpace(dataDir string, databaseBytes int64) error {
	available, err := availableDiskBytes(dataDir)
	if err != nil {
		if errors.Is(err, errDiskSpaceCheckUnavailable) {
			return nil
		}
		return fmt.Errorf("check free disk space for pre-migration backup: %w", err)
	}
	return checkBackupDiskSpace(available, databaseBytes)
}
