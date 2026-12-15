package importer

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// ParseXFSReport parses `xfs_quota -x -c 'report -ubn -N' <mount>`:
//
//	#1001   36664   0   1048576   00 [--------]
//
// (uid, blocks used, soft, hard in KiB, warnings, grace).
func ParseXFSReport(out string) (map[int]Quota, error) {
	q := map[int]Quota{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || !strings.HasPrefix(f[0], "#") {
			continue
		}
		uid, err1 := strconv.Atoi(strings.TrimPrefix(f[0], "#"))
		used, err2 := strconv.ParseInt(f[1], 10, 64)
		hard, err3 := strconv.ParseInt(f[3], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, fmt.Errorf("unexpected xfs_quota line %q", sc.Text())
		}
		q[uid] = Quota{UsedKB: used, HardKB: hard}
	}
	return q, sc.Err()
}

// ReadXFSQuota runs xfs_quota for the user quotas of mount (needs root).
func ReadXFSQuota(ctx context.Context, mount string) (map[int]Quota, error) {
	out, err := exec.CommandContext(ctx, "xfs_quota", "-x", "-c", "report -ubn -N", mount).Output()
	if err != nil {
		return nil, fmt.Errorf("xfs_quota: %w", err)
	}
	return ParseXFSReport(string(out))
}
