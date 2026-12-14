package control

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
	log "github.com/sirupsen/logrus"
	"github.com/wyx2685/v2node/conf"
)

const (
	mb = 1 << 20
	// Headroom kept free beyond the update itself, so the machine is not left
	// at zero bytes for the node and the system while the update runs.
	updateMargin = 50 * mb
	// Assumed size of a release zip when the server does not say.
	defaultZipSize = 64 * mb
	// journalctl keeps at most this much after a vacuum.
	journalKeep = "200M"
)

// Swapped out in tests.
var (
	freeBytes = func(path string) (uint64, error) {
		u, err := disk.Usage(path)
		if err != nil {
			return 0, err
		}
		return u.Free, nil
	}
	vacuumJournal = func() {
		run(20*time.Second, "journalctl", "--vacuum-size="+journalKeep)
	}
	tempRoots = func() []string { return []string{os.TempDir(), "/tmp", "/var/tmp"} }
)

// errDiskFull is what the admin sees in the panel, so it says what is free,
// what is needed and what was already cleaned.
type errDiskFull struct {
	dir     string
	free    uint64
	need    uint64
	cleaned uint64
	biggest string
}

// The panel shows 200 characters, so the detail stays short: totals only,
// and what fills the disk before the advice.
func (e *errDiskFull) Error() string {
	msg := fmt.Sprintf("disk full: %d MB free on %s, need ~%d MB", e.free/mb, e.dir, e.need/mb)
	if e.cleaned >= mb {
		msg += fmt.Sprintf(" (cleaned %d MB)", e.cleaned/mb)
	}
	if e.biggest != "" {
		msg += "; " + e.biggest
	}
	return msg + "; free space then retry"
}

// cleanup tracks what was removed to make room, for the result detail.
type cleanup struct {
	parts []string
	total uint64
}

func (c *cleanup) add(what string, n uint64) {
	// Below a megabyte it would read "0 MB", which says nothing.
	if n < mb {
		return
	}
	c.parts = append(c.parts, fmt.Sprintf("%s %d MB", what, n/mb))
	c.total += n
}

func (c *cleanup) String() string {
	if c.total == 0 {
		return ""
	}
	return fmt.Sprintf("cleaned %d MB: %s", c.total/mb, strings.Join(c.parts, ", "))
}

// Older versions staged a release in a numbered directory under the OS
// temp directory. Never recursively remove a matching directory or an
// unrelated .update directory next to a shared installation.
func removeLeftovers(target string, c *cleanup) {
	var freed uint64
	removeFile := func(path string) {
		info, err := os.Lstat(path)
		if err == nil && info.Mode().IsRegular() && os.Remove(path) == nil {
			freed += uint64(info.Size())
		}
	}
	removeDir := func(dir string) {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return
		}
		removeFile(filepath.Join(dir, "release.zip"))
		removeFile(filepath.Join(dir, "v2node"))
		_ = os.Remove(dir) // only succeeds if empty
	}
	for _, root := range tempRoots() {
		matches, _ := filepath.Glob(filepath.Join(root, "v2node-update*"))
		for _, dir := range matches {
			suffix := strings.TrimPrefix(filepath.Base(dir), "v2node-update")
			if _, err := strconv.ParseUint(suffix, 10, 32); err == nil {
				removeDir(dir)
			}
		}
	}
	removeDir(updateWorkDir(target))
	removeFile(target + ".new")
	c.add("old update files", freed)
}

// roomMaker frees space when a write would not fit, at most once per update:
// first the agent's own logs, then optional host maintenance.
type roomMaker struct {
	configPath string
	cleaned    cleanup
	tried      bool
}

// ensure checks that dir has need bytes free, freeing logs once if not.
func (r *roomMaker) ensure(dir string, need uint64) error {
	free, err := freeBytes(dir)
	if err != nil {
		// Cannot tell; let the write itself fail with a real error.
		return nil
	}
	if free >= need {
		return nil
	}
	if !r.tried {
		r.tried = true
		freeLogs(r.configPath, dir, &r.cleaned, func() bool {
			after, err := freeBytes(dir)
			return err == nil && after < need
		})
		if after, err := freeBytes(dir); err == nil {
			free = after
		}
		if free >= need {
			return nil
		}
	}
	return &errDiskFull{dir: dir, free: free, need: need, cleaned: r.cleaned.total, biggest: biggestDirsFunc(dir, 2)}
}

// freeLogs empties the log files named in this agent's own config and
// vacuums the journal, which is where the logs go by default. Files are
// truncated, not removed, so the running process keeps writing to them.
func freeLogs(configPath, dir string, c *cleanup, stillLow func() bool) {
	var own uint64
	for _, p := range ownLogFiles(configPath) {
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if err := os.Truncate(p, 0); err != nil {
			log.WithField("path", p).Warn("control: could not empty log file")
			continue
		}
		own += uint64(info.Size())
	}
	c.add("v2node logs", own)
	if !manageHostLogs() || !stillLow() {
		return
	}
	before, err := freeBytes(dir)
	vacuumJournal()
	if after, statErr := freeBytes(dir); err == nil && statErr == nil && after > before {
		c.add("journal", after-before)
	}
	if !stillLow() {
		return
	}
	before, err = freeBytes(dir)
	cleanPackages()
	if after, statErr := freeBytes(dir); err == nil && statErr == nil && after > before {
		c.add("package cache", after-before)
	}
}

// ownLogFiles lists the Log.Output and Log.Access files from the agent's
// config, skipping the special values xray takes instead of a path.
func ownLogFiles(configPath string) []string {
	if configPath == "" {
		return nil
	}
	c := conf.New()
	if err := c.LoadFromPath(configPath); err != nil {
		return nil
	}
	var out []string
	for _, p := range []string{c.LogConfig.Output, c.LogConfig.Access} {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "", "none", "stdout", "stderr":
			continue
		}
		out = append(out, p)
	}
	return out
}

// Disk use above this makes the agent clean up on its own.
const autoCleanUsage = 0.95

// The panel keeps this many characters of a notice.
const maxNotice = 200

// FreeSpaceIfLow cleans up when the disk holding the agent is nearly full:
// first update leftovers and agent logs, then optional host maintenance.
// If the disk is still nearly full it names what fills it.
func FreeSpaceIfLow(configPath string) string {
	target, err := executablePath()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	dir := filepath.Dir(target)
	used, err := usedFraction(dir)
	if err != nil || used < autoCleanUsage {
		return ""
	}
	var c cleanup
	removeLeftovers(target, &c)
	stillLow := func() bool {
		after, err := usedFraction(dir)
		return err == nil && after >= autoCleanUsage
	}
	if stillLow() {
		freeLogs(configPath, dir, &c, stillLow)
	}
	big := ""
	if stillLow() {
		big = biggestDirsFunc(dir, 3)
	}
	note := formatNotice(used, dir, big, c.String())
	log.Warn("control: " + note)
	return note
}

// formatNotice puts what still fills the disk before the cleaning breakdown:
// the panel keeps 200 characters and the breakdown is the part that can go.
func formatNotice(used float64, dir, big, done string) string {
	note := fmt.Sprintf("disk %.0f%% full on %s", used*100, dir)
	if big != "" {
		note += "; " + big
	}
	if done == "" {
		done = "nothing left to clean"
	}
	note += "; " + done
	if len(note) > maxNotice {
		note = note[:maxNotice-3] + "..."
	}
	return note
}

// Swapped out in tests.
var usedFraction = func(path string) (float64, error) {
	u, err := disk.Usage(path)
	if err != nil || u.Total == 0 {
		return 0, fmt.Errorf("disk usage unavailable")
	}
	return float64(u.Total-u.Free) / float64(u.Total), nil
}

// updateWorkDir is where the download lands: next to the binary, so a small
// or full /tmp does not block the update and only one filesystem has to have
// room.
func updateWorkDir(target string) string {
	return filepath.Join(filepath.Dir(target), ".update")
}
