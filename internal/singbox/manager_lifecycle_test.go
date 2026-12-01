package singbox

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func lifecycleChild(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagerStopProcess$")
	cmd.Env = append(os.Environ(), "ROUTEBOX_TEST_STOP_PROCESS=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if line, readErr := bufio.NewReader(stdout).ReadString('\n'); readErr != nil || line != "ready\n" {
		t.Fatal("fixture did not start", readErr)
	}
	return cmd
}

func TestOldProcessExitCannotForgetReplacement(t *testing.T) {
	old, next := lifecycleChild(t), lifecycleChild(t)
	oldDone, nextDone, reaped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m := NewManager("unused", filepath.Join(t.TempDir(), "config.json"))
	m.cmd, m.running, m.waitDone = old, true, oldDone
	m.mu.Lock()
	go func() { m.waitProcess(old, oldDone); close(reaped) }()
	if err := old.Process.Kill(); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	// Model a replacement installed while the old Wait callback is pending.
	m.cmd, m.running, m.waitDone = next, true, nextDone
	m.mu.Unlock()
	select {
	case <-reaped:
	case <-time.After(3 * time.Second):
		t.Fatal("old process was not reaped")
	}
	select {
	case <-nextDone:
		t.Fatal("old exit closed replacement completion channel")
	default:
	}
	select {
	case <-oldDone:
	default:
		t.Fatal("old process completion was not reported")
	}
	if !m.Running() || m.cmd != next {
		t.Fatal("old exit forgot the replacement process")
	}
}

func TestStartWaitsForPreviousStopCleanup(t *testing.T) {
	m := newRunningStopTestManager(t)
	m.binPath = filepath.Join(t.TempDir(), "missing-binary")
	cleaning, release, stopped, started := make(chan struct{}), make(chan struct{}), make(chan error, 1), make(chan error, 1)
	go func() { stopped <- m.stop(func() { close(cleaning); <-release }) }()
	select {
	case <-cleaning:
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not reach cleanup")
	}
	go func() { started <- m.Start(context.Background()) }()
	select {
	case <-started:
		close(release)
		<-stopped
		t.Fatal("a replacement start ran during previous network cleanup")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("expected missing fixture binary")
		}
	case <-time.After(time.Second):
		t.Fatal("start remained blocked")
	}
}

func TestManagerStartupDetectsEarlyExitAndCanRestart(t *testing.T) {
	dir := t.TempDir()
	binary, configPath := filepath.Join(dir, "fake-core"), filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROUTEBOX_FIXTURE_TEST_BINARY", os.Args[0])
	t.Setenv("ROUTEBOX_TEST_STOP_PROCESS", "1")
	writeCore := func(fails bool) {
		t.Helper()
		body := "#!/bin/sh\nif [ \"$1\" = check ]; then exit 0; fi\n"
		if fails {
			body += "exit 71\n"
		} else {
			body += "exec \"$ROUTEBOX_FIXTURE_TEST_BINARY\" -test.run=^TestManagerStopProcess$\n"
		}
		if err := os.WriteFile(binary, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m := NewManager(binary, configPath)
	m.SetProbeMode() // No TUN, capabilities, host inspection or route cleanup.
	t.Cleanup(func() { _ = m.stop(func() { t.Error("probe performed host cleanup") }) })
	writeCore(true)
	for i := 0; i < 5; i++ {
		if err := m.Start(context.Background()); err == nil || m.Running() || m.LastError() == "" {
			t.Fatal("early exit accepted", err)
		}
	}
	writeCore(false)
	for i := 0; i < 3; i++ {
		if err := m.Start(context.Background()); err != nil || !m.Running() || m.LastError() != "" {
			t.Fatal("restart lost live child", err)
		}
		if err := m.stop(func() { t.Error("probe performed host cleanup") }); err != nil {
			t.Fatal(err)
		}
		if m.Running() {
			t.Fatal("stopped process still running")
		}
	}
}

func TestCanceledStartDoesNotLaunchChild(t *testing.T) {
	m := NewManager("unused", filepath.Join(t.TempDir(), "config.json"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Start(ctx); err != context.Canceled || m.Running() || m.cmd != nil {
		t.Fatal("canceled start changed runtime", err)
	}
}

func TestStopReleasesOwnedListener(t *testing.T) {
	path := filepath.Join(t.TempDir(), "listener")
	t.Setenv("ROUTEBOX_TEST_SOCKET_PATH", path)
	m := newRunningStopTestManager(t)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture is a harmless child holding only its own loopback socket.
	if listener, bindErr := net.Listen("tcp4", string(body)); bindErr == nil {
		_ = listener.Close()
		t.Fatal("fixture did not own its listener")
	}
	if err = m.stop(func() {}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", string(body))
	if err != nil {
		t.Fatal("normal stop left the owned port occupied", err)
	}
	_ = listener.Close()
}
