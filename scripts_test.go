package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The hook scripts are tested by running them against a throwaway HOME. The
// test binary doubles as the daemon: started with CC_FAKE_DAEMON=1 it only
// stays alive, so no test talks to Discord.
func TestMain(m *testing.M) {
	if os.Getenv("CC_FAKE_HOOK_PARENT") == "1" {
		// Runs a hook script as its child, as Claude Code does (runUnder).
		// The daemon the script starts is this binary too.
		os.Unsetenv("CC_FAKE_HOOK_PARENT")
		cmd := exec.Command(os.Args[1], os.Args[2:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	switch os.Getenv("CC_FAKE_DAEMON") {
	case "1":
		setupLog(os.Args[1:])
		fmt.Println("fake daemon running")
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	case "crash":
		setupLog(os.Args[1:])
		fmt.Println("to stdout")
		fmt.Fprintln(os.Stderr, "to stderr")
		panic("fake daemon crashed")
	}
	os.Exit(m.Run())
}

// findBash returns the bash the plugin hooks run under: Git Bash on Windows
// (System32\bash.exe would be WSL), the system bash elsewhere.
func findBash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		if p, err := exec.LookPath("bash"); err == nil {
			return p
		}
		t.Skip("bash not found")
	}
	if p := os.Getenv("CLAUDE_CODE_GIT_BASH_PATH"); p != "" {
		return p
	}
	if git, err := exec.LookPath("git"); err == nil {
		for _, rel := range []string{`..\bin\bash.exe`, `..\..\bin\bash.exe`} {
			p := filepath.Join(filepath.Dir(git), rel)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	t.Skip("Git Bash not found")
	return ""
}

type scriptHome struct {
	t    *testing.T
	bash string
	dir  string // stands in for $HOME
}

func newScriptHome(t *testing.T) *scriptHome {
	return newScriptHomeAt(t, t.TempDir())
}

func newScriptHomeAt(t *testing.T, dir string) *scriptHome {
	h := &scriptHome{t: t, bash: findBash(t), dir: dir}
	os.MkdirAll(h.claude("bin"), 0755)
	t.Cleanup(func() {
		for _, pid := range h.daemonPids() {
			killPid(pid)
		}
	})
	return h
}

// daemonPids lists the processes running this home's daemon binary, whether
// or not the pid file names them.
func (h *scriptHome) daemonPids() []int {
	bin := h.claude("bin", daemonBinaryName())
	var out []byte
	if runtime.GOOS == "windows" {
		out, _ = exec.Command("powershell.exe", "-NoProfile", "-Command",
			`Get-CimInstance Win32_Process -Filter "Name='`+daemonBinaryName()+`'" | Where-Object { $_.ExecutablePath -eq '`+bin+`' } | ForEach-Object { $_.ProcessId }`).Output()
	} else {
		out, _ = exec.Command("pgrep", "-f", bin).Output()
	}
	var pids []int
	for _, field := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(field); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (h *scriptHome) claude(elem ...string) string {
	return filepath.Join(append([]string{h.dir, ".claude"}, elem...)...)
}

// installFakeDaemon puts the test binary where start.sh expects the daemon,
// with a version file that matches the script so nothing is downloaded.
func (h *scriptHome) installFakeDaemon() {
	h.t.Helper()
	src, err := os.Executable()
	if err != nil {
		h.t.Fatal(err)
	}
	bin := h.claude("bin", daemonBinaryName())
	copyFile(h.t, src, bin)
	os.WriteFile(bin+".version", []byte(scriptVersion(h.t)+"\n"), 0644)
}

// run executes scripts/<name> the way a hook does: input JSON on stdin,
// output read from a pipe until it closes.
func (h *scriptHome) run(name, stdin string) string {
	h.t.Helper()
	out, err := h.exec(name, stdin)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// runUnder runs scripts/<name> as run does, as a child of the executable
// at parent: a copy of the test binary, named as a process the script should
// find among its ancestors.
func (h *scriptHome) runUnder(parent, name, stdin string) string {
	h.t.Helper()
	cmd := exec.Command(parent, h.bash, filepath.Join("scripts", name))
	cmd.Env = append(os.Environ(), "HOME="+h.dir, "CC_FAKE_DAEMON=1", "CC_FAKE_HOOK_PARENT=1", "CC_DISCORD_PRESENCE_CLAUDE_PROCESS="+fakeClaudeCode)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("%s failed: %v\n%s", name, err, out)
	}
	return string(out)
}

// exec is run for use from other goroutines, which can't call t.Fatal.
func (h *scriptHome) exec(name, stdin string) (string, error) {
	cmd := exec.Command(h.bash, filepath.Join("scripts", name))
	// The scripts look for Claude Code under a name no real process has, so
	// the Claude Code running these tests doesn't count; startClaudeCode
	// starts stand-ins.
	cmd.Env = append(os.Environ(), "HOME="+h.dir, "CC_FAKE_DAEMON=1", "CC_DISCORD_PRESENCE_CLAUDE_PROCESS="+fakeClaudeCode)
	cmd.Stdin = strings.NewReader(stdin)
	// A daemon that inherits the script's output pipe keeps it open after
	// the script exits; Claude Code then waits on the hook until it times out.
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) {
		return string(out), fmt.Errorf("%s exited but its output pipe stayed open (inherited by the daemon)\n%s", name, out)
	}
	if err != nil {
		return string(out), fmt.Errorf("%s failed: %v\n%s", name, err, out)
	}
	return string(out), nil
}

func (h *scriptHome) pidFile() int {
	data, _ := os.ReadFile(h.claude("discord-presence.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

func (h *scriptHome) writePidFile(pid int) {
	os.WriteFile(h.claude("discord-presence.pid"), []byte(strconv.Itoa(pid)), 0644)
}

// daemonRunning reports whether pid is a live process running the daemon
// binary (here: the fake one start.sh launched).
func (h *scriptHome) daemonRunning(pid int) bool {
	if runtime.GOOS == "windows" {
		out, _ := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
		return strings.Contains(string(out), `"`+daemonBinaryName()+`"`)
	}
	out, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "args=").Output()
	return strings.Contains(string(out), daemonBinaryName())
}

// startUnrelatedProcess starts a long-lived process that is not the daemon,
// standing in for whatever reuses a stale pid. It reports whether it is
// still alive.
func startUnrelatedProcess(t *testing.T, args ...string) (pid int, alive func() bool) {
	t.Helper()
	src, _ := os.Executable()
	name := "unrelated"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	copyFile(t, src, exe)

	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "CC_FAKE_DAEMON=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })

	return cmd.Process.Pid, func() bool {
		select {
		case <-exited:
			return false
		case <-time.After(200 * time.Millisecond):
			return true
		}
	}
}

func daemonBinaryName() string {
	name := fmt.Sprintf("cc-discord-presence-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func scriptVersion(t *testing.T) string {
	data, err := os.ReadFile(filepath.Join("scripts", "start.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^VERSION="(v[^"]+)"`).FindSubmatch(data)
	if m == nil {
		t.Fatal("VERSION not found in start.sh")
	}
	return string(m[1])
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
}

func killPid(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

// hookInput is the JSON Claude Code sends a SessionStart/SessionEnd hook.
func hookInput(t *testing.T, sessionID, transcript string) string {
	t.Helper()
	data, err := json.Marshal(map[string]string{"session_id": sessionID, "transcript_path": transcript})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// waitDaemonStopped polls, since taskkill returns before the process is gone.
func (h *scriptHome) waitDaemonStopped(pid int) bool {
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if !h.daemonRunning(pid) {
			return true
		}
	}
	return false
}

func skipUnlessWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("on macOS and Linux sessions are tracked by the parent pid")
	}
}

// Compaction fires SessionStart again for the same session, with no
// SessionEnd to match it.
func TestScriptsStopDaemonAfterCompactedSession(t *testing.T) {
	skipUnlessWindows(t)
	h := newScriptHome(t)
	h.installFakeDaemon()

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("start.sh", hookInput(t, "session-a", "")) // after /compact
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.waitDaemonStopped(pid) {
		t.Error("daemon still running after the only session ended")
	}
}

func TestScriptsKeepDaemonWhileAnotherSessionRuns(t *testing.T) {
	skipUnlessWindows(t)
	h := newScriptHome(t)
	h.installFakeDaemon()

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("start.sh", hookInput(t, "session-b", ""))
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.daemonRunning(pid) {
		t.Fatal("daemon stopped while session-b still runs")
	}

	h.run("stop.sh", hookInput(t, "session-b", ""))
	if !h.waitDaemonStopped(pid) {
		t.Error("daemon still running after both sessions ended")
	}
}

// A session that crashed or whose window was closed never runs SessionEnd;
// its transcript stops changing.
func TestScriptsIgnoreSessionThatEndedWithoutHook(t *testing.T) {
	skipUnlessWindows(t)
	h := newScriptHome(t)
	h.installFakeDaemon()

	crashed := filepath.Join(t.TempDir(), "crashed.jsonl")
	os.WriteFile(crashed, []byte("{}\n"), 0644)
	h.run("start.sh", hookInput(t, "session-crashed", crashed)) // no stop.sh follows
	old := time.Now().Add(-13 * time.Hour)
	os.Chtimes(crashed, old, old)

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.waitDaemonStopped(pid) {
		t.Error("daemon kept running for a session idle for 13 hours")
	}
}

// transcript creates a session transcript under ~/.claude/projects, last
// written age ago.
func (h *scriptHome) transcript(sessionID string, age time.Duration) string {
	h.t.Helper()
	dir := h.claude("projects", "C--work-kadens")
	os.MkdirAll(dir, 0755)
	path := filepath.Join(dir, sessionID+".jsonl")
	os.WriteFile(path, []byte("{}\n"), 0644)
	at := time.Now().Add(-age)
	os.Chtimes(path, at, at)
	return path
}

const fakeClaudeCode = "cctestclaude"

// startClaudeCode starts a stand-in for a running Claude Code session, or
// with args, for another mode of the claude executable.
func (h *scriptHome) startClaudeCode(args ...string) {
	h.t.Helper()
	h.startClaudeCodeIn(h.t.TempDir(), args...)
}

func (h *scriptHome) startClaudeCodeIn(dir string, args ...string) {
	h.t.Helper()
	name := fakeClaudeCode
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	startProcessAt(h.t, filepath.Join(dir, name), args...)
}

// Sessions started before the plugin was installed (or by an older version
// of it) ran no SessionStart hook and have no marker. Closing another session
// must not take the card away from them.
func TestStopScriptKeepsDaemonWhileAnotherClaudeCodeRuns(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	h.startClaudeCode() // the session ending, still running during its hook
	h.startClaudeCode() // a session started before the plugin was installed

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.daemonRunning(pid) {
		t.Error("daemon stopped while another Claude Code session runs")
	}
}

// The ending session runs stop.sh, so it is the script's parent, and BSD
// pgrep (macOS) leaves out its own ancestors. Uncounted, it made stop.sh take
// one other session for none, and stop the daemon while that one ran.
func TestStopScriptCountsTheEndingSessionAsItsParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows lists processes with PowerShell, which has no such rule")
	}
	h := newScriptHome(t)
	h.installFakeDaemon()
	h.startClaudeCode() // another session

	// The ending session: a process named like Claude Code that runs the
	// hooks, as their parent
	src, _ := os.Executable()
	endingSession := filepath.Join(t.TempDir(), fakeClaudeCode)
	copyFile(t, src, endingSession)
	h.runUnder(endingSession, "start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	out := h.runUnder(endingSession, "stop.sh", hookInput(t, "session-a", ""))

	if !strings.Contains(out, "another Claude Code session") {
		t.Errorf("stop.sh didn't count the other session:\n%s", out)
	}
	if !h.daemonRunning(pid) {
		t.Error("daemon stopped while another Claude Code session runs")
	}
}

func TestStopScriptStopsDaemonWhenNoOtherClaudeCodeRuns(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	h.startClaudeCode() // the session ending

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.waitDaemonStopped(pid) {
		t.Error("daemon still running after the last Claude Code session ended")
	}
}

// Claude in Chrome keeps claude --chrome-native-host running for as long as
// Chrome is open; counted as a session, it kept the daemon running for good.
func TestStopScriptStopsDaemonWhenOnlyHelpersRun(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	h.startClaudeCode() // the session ending
	h.startClaudeCode("--chrome-native-host")
	h.startClaudeCode("mcp", "serve")

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.waitDaemonStopped(pid) {
		t.Error("daemon still running after the last session ended, with only helpers left")
	}
}

// The Claude desktop app's executable is also claude.exe, under
// AnthropicClaude.
func TestStopScriptStopsDaemonWhileDesktopAppRuns(t *testing.T) {
	skipUnlessWindows(t)
	h := newScriptHome(t)
	h.installFakeDaemon()
	h.startClaudeCode() // the session ending
	h.startClaudeCodeIn(filepath.Join(t.TempDir(), "AnthropicClaude", "app-1.2.3"))

	h.run("start.sh", hookInput(t, "session-a", ""))
	pid := h.pidFile()
	h.run("stop.sh", hookInput(t, "session-a", ""))

	if !h.waitDaemonStopped(pid) {
		t.Error("daemon still running after the last session ended, with only the desktop app left")
	}
}

func TestStopScriptStopsDaemonWhenEverySessionEnded(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	a, b := h.transcript("session-a", 0), h.transcript("session-b", 0)

	h.run("start.sh", hookInput(t, "session-a", a))
	pid := h.pidFile()
	h.run("start.sh", hookInput(t, "session-b", b))
	h.run("stop.sh", hookInput(t, "session-b", b))
	h.run("stop.sh", hookInput(t, "session-a", a))

	if !h.waitDaemonStopped(pid) {
		t.Error("daemon still running after every session ended")
	}
}

// A pid file left behind by a daemon that is gone (reboot, Discord not
// running) can name a pid the OS has since given to another program.
func TestStopScriptSparesProcessThatReusedDaemonPid(t *testing.T) {
	h := newScriptHome(t)
	pid, alive := startUnrelatedProcess(t)
	h.writePidFile(pid)

	h.run("stop.sh", "")

	if !alive() {
		t.Errorf("stop.sh killed pid %d, which is not the daemon", pid)
	}
}

// Without a pid file stop.sh falls back to stopping the daemon by name. It
// matched any command line containing cc-discord-presence: an editor open on
// this repository, or the tests themselves (cc-discord-presence.test).
func TestStopScriptWithoutPidFileSparesOtherProcesses(t *testing.T) {
	h := newScriptHome(t)
	_, alive := startUnrelatedProcess(t, filepath.Join(t.TempDir(), "cc-discord-presence", "main.go"))

	h.run("stop.sh", "")

	if !alive() {
		t.Error("stop.sh killed a process that only mentions cc-discord-presence in its arguments")
	}
}

// The fallback still stops a daemon that runs without a pid file.
func TestStopScriptWithoutPidFileStopsDaemon(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	cmd := exec.Command(h.claude("bin", daemonBinaryName()))
	cmd.Env = append(os.Environ(), "CC_FAKE_DAEMON=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })

	h.run("stop.sh", "")

	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Error("stop.sh left the daemon running when there was no pid file")
	}
}

// The README tells users to check ~/.claude/discord-presence.log; it is the
// only place a Discord connection error shows up. The home has a space, as
// Windows profile folders like "C:\Users\John Doe" do.
func TestStartScriptWritesDaemonLog(t *testing.T) {
	h := newScriptHomeAt(t, filepath.Join(t.TempDir(), "John Doe"))
	h.installFakeDaemon()

	h.run("start.sh", "")

	deadline := time.Now().Add(5 * time.Second)
	for {
		data, _ := os.ReadFile(h.claude("discord-presence.log"))
		if strings.Contains(string(data), "fake daemon running") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon output never reached discord-presence.log (got %q)", data)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestStartScriptStartsDaemonWhenPidFileNamesAnotherProcess(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	pid, _ := startUnrelatedProcess(t)
	h.writePidFile(pid)

	out := h.run("start.sh", "")

	if got := h.pidFile(); got == pid || !h.daemonRunning(got) {
		t.Errorf("start.sh did not start the daemon (pid file: %d, unrelated process: %d)\n%s", got, pid, out)
	}
}

// Several terminals opened at once run SessionStart together. Each found no
// daemon and started one; only the last went into the pid file, and the
// others were never stopped.
func TestStartScriptStartsOneDaemonForSessionsStartingTogether(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for _, id := range []string{"session-a", "session-b", "session-c"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := h.exec("start.sh", hookInput(t, id, "")); err != nil {
				errs <- err
			}
		}(id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	if pids := h.daemonPids(); len(pids) != 1 {
		t.Errorf("%d daemons running for 3 sessions started together (%v), want 1", len(pids), pids)
	}
}

// A start.sh killed while holding the lock leaves it behind. Claude Code
// kills the SessionStart hook after 10 seconds, so an older lock is stale.
func TestStartScriptBreaksLockLeftByKilledScript(t *testing.T) {
	h := newScriptHome(t)
	h.installFakeDaemon()
	lock := h.claude("discord-presence-start.lock")
	os.WriteFile(lock, []byte("1\n"), 0644)
	old := time.Now().Add(-20 * time.Second)
	os.Chtimes(lock, old, old)

	start := time.Now()
	h.run("start.sh", hookInput(t, "session-a", ""))

	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("start.sh waited %s on a lock left 20 seconds ago", took.Round(time.Second))
	}
	if !h.daemonRunning(h.pidFile()) {
		t.Error("daemon not started")
	}
}

// The script holding the lock can still be downloading the daemon when the
// others stop waiting for it. Going on without the lock, each of them
// downloaded and started one too.
func TestStartScriptLeavesDaemonToLockHolder(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the lock (8 seconds)")
	}
	h := newScriptHome(t)
	h.installFakeDaemon()
	os.WriteFile(h.claude("discord-presence-start.lock"), []byte("1\n"), 0644) // held by a script still downloading

	start := time.Now()
	out := h.run("start.sh", hookInput(t, "session-a", ""))

	// Claude Code kills the hook after 10 seconds
	if took := time.Since(start); took >= 10*time.Second {
		t.Errorf("start.sh took %s, past the SessionStart hook's 10-second timeout", took.Round(100*time.Millisecond))
	}
	if pids := h.daemonPids(); len(pids) != 0 {
		t.Errorf("start.sh started a daemon (%v) while another script held the lock\n%s", pids, out)
	}
}
