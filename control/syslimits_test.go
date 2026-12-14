package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateSystem points every system path the cleanup touches at a scratch
// directory, so no test can reach the real /var/log, /etc or package cache.
func isolateSystem(t *testing.T, logDir string) {
	t.Helper()
	etc := filepath.Join(filepath.Dir(logDir), "etc")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldJ, oldRDir, oldR, oldPkg, oldRestart, oldBig := journaldDropIn, rsyslogDir, rsyslogDropIn, cleanPackages, restartService, biggestDirsFunc
	t.Cleanup(func() {
		journaldDropIn, rsyslogDir, rsyslogDropIn, cleanPackages, restartService, biggestDirsFunc = oldJ, oldRDir, oldR, oldPkg, oldRestart, oldBig
	})
	t.Setenv("V2NODE_MANAGE_HOST_LOGS", "1")
	journaldDropIn = filepath.Join(etc, "systemd", "journald.conf.d", "99-mosvpn-v2node.conf")
	rsyslogDir = filepath.Join(etc, "rsyslog.d")
	rsyslogDropIn = filepath.Join(rsyslogDir, "30-mosvpn-v2node.conf")
	cleanPackages = func() {}
	restartService = func(string) {}
	biggestDirsFunc = func(string, int) string { return "biggest: /var/log 7120 MB" }
}

func TestDefaultCleanupLeavesHostAlone(t *testing.T) {
	h := newUpdateHost(t, nil, 200)
	t.Setenv("V2NODE_MANAGE_HOST_LOGS", "")
	usedFraction = func(string) (float64, error) { return 0.99, nil }
	cleanPackages = func() { t.Fatal("cleaned host package cache") }
	LimitNodeLogs()
	FreeSpaceIfLow(h.config)
	if h.vacuums != 0 {
		t.Fatal("cleaned host journal")
	}
	if _, err := os.Stat(journaldDropIn); !os.IsNotExist(err) {
		t.Fatal("changed host journald settings")
	}
}

func TestLimitNodeLogsWritesDropInsOnce(t *testing.T) {
	isolateSystem(t, filepath.Join(t.TempDir(), "var-log"))
	if err := os.MkdirAll(rsyslogDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var restarted []string
	restartService = func(name string) { restarted = append(restarted, name) }

	limitNodeLogs()
	j, _ := os.ReadFile(journaldDropIn)
	r, _ := os.ReadFile(rsyslogDropIn)
	if !strings.Contains(string(j), "SystemMaxUse=200M") || !strings.Contains(string(r), "$programname == 'v2node' then stop") {
		t.Fatalf("journald=%q rsyslog=%q", j, r)
	}
	if strings.Join(restarted, ",") != "systemd-journald,rsyslog" {
		t.Fatalf("restarted %v", restarted)
	}

	// Already in place: no rewrite, no restart.
	restarted = nil
	limitNodeLogs()
	if len(restarted) != 0 {
		t.Fatalf("restarted again: %v", restarted)
	}
}

func TestLimitNodeLogsSkipsRsyslogWhenAbsent(t *testing.T) {
	isolateSystem(t, filepath.Join(t.TempDir(), "var-log"))
	limitNodeLogs()
	if _, err := os.Stat(rsyslogDropIn); !os.IsNotExist(err) {
		t.Fatal("rsyslog drop-in written on a machine without rsyslog")
	}
}

func TestDiskFullDetailNamesWhatFillsTheDisk(t *testing.T) {
	e := &errDiskFull{dir: "/usr/local/v2node", free: 0, need: 176 * mb, cleaned: 340 * mb, biggest: "biggest: /var/log 7120 MB, /root 1043 MB"}
	want := "disk full: 0 MB free on /usr/local/v2node, need ~176 MB (cleaned 340 MB); biggest: /var/log 7120 MB, /root 1043 MB; free space then retry"
	if got := e.Error(); got != want {
		t.Fatalf("got %q", got)
	}
	if len(want) > 200 {
		t.Fatalf("detail is %d chars, the panel shows 200", len(want))
	}
}
