package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("CHORONG_SERVICE_TEST_LOCK") == "1" {
		holdTestLockChild()
		return
	}
	os.Exit(m.Run())
}

func holdTestLockChild() {
	path := os.Getenv("CHORONG_SERVICE_TEST_LOCK_PATH")
	var (
		lock *InstanceLock
		err  error
	)
	if os.Getenv("CHORONG_SERVICE_TEST_LOCK_SHARED") == "1" {
		lock, err = AcquireSharedLock(path)
	} else {
		lock, err = AcquireLock(path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer func() { _ = lock.Close() }()
	fmt.Println("locked")
	_ = os.Stdout.Sync()
	for {
		time.Sleep(time.Hour)
	}
}

func startLockChild(t *testing.T, lockPath string) (int, func()) {
	t.Helper()
	return startLockChildMode(t, lockPath, false)
}

func startLockChildMode(t *testing.T, lockPath string, shared bool) (int, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // G204: re-exec test binary
	env := append(os.Environ(),
		"CHORONG_SERVICE_TEST_LOCK=1",
		"CHORONG_SERVICE_TEST_LOCK_PATH="+lockPath,
	)
	if shared {
		env = append(env, "CHORONG_SERVICE_TEST_LOCK_SHARED=1")
	}
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	if _, err := stdout.Read(buf); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	return cmd.Process.Pid, func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

func TestAcquireLockRecordsPIDAndBlocksInProcess(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "nested", "tool.lock")

	lock, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock() error = %v", err)
	}
	if lock.Path() != lockPath {
		t.Fatalf("Path() = %q, want %q", lock.Path(), lockPath)
	}

	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lock file: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != strconv.Itoa(os.Getpid()) {
		t.Fatalf("lock PID = %q, want %d", got, os.Getpid())
	}

	// Second acquisition in same process returns AlreadyRunningError with PID and path.
	_, err = AcquireLock(lockPath)
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second AcquireLock() = %v, want ErrAlreadyRunning", err)
	}
	var runningErr *AlreadyRunningError
	if !errors.As(err, &runningErr) {
		t.Fatalf("second AcquireLock() error type = %T, want *AlreadyRunningError", err)
	}
	if runningErr.PID != os.Getpid() || runningErr.Path != lockPath {
		t.Fatalf("AlreadyRunningError = %+v, want PID=%d Path=%q", runningErr, os.Getpid(), lockPath)
	}

	// InspectLock reports held with current PID while held in-process.
	pid, held, err := InspectLock(lockPath)
	if err != nil || !held || pid != os.Getpid() {
		t.Fatalf("InspectLock(held) = (%d, %v, %v), want (%d, true, nil)", pid, held, err, os.Getpid())
	}

	// Close is idempotent and releases the lock for reacquisition.
	if err := lock.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}

	pid, held, err = InspectLock(lockPath)
	if err != nil || held || pid != 0 {
		t.Fatalf("InspectLock(released) = (%d, %v, %v), want (0, false, nil)", pid, held, err)
	}

	lock2, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire after Close() = %v", err)
	}
	if err := lock2.Close(); err != nil {
		t.Fatalf("lock2.Close() = %v", err)
	}
}

func TestAcquireLockAndInspectAcrossProcesses(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "daemon.lock")

	// Missing lock file reports not held.
	pid, held, err := InspectLock(lockPath)
	if err != nil || held || pid != 0 {
		t.Fatalf("InspectLock(missing) = (%d, %v, %v), want (0, false, nil)", pid, held, err)
	}

	childPID, stop := startLockChild(t, lockPath)

	pid, held, err = InspectLock(lockPath)
	if err != nil || !held || pid != childPID {
		stop()
		t.Fatalf("InspectLock(child) = (%d, %v, %v), want (%d, true, nil)", pid, held, err, childPID)
	}

	_, err = AcquireLock(lockPath)
	if !errors.Is(err, ErrAlreadyRunning) {
		stop()
		t.Fatalf("AcquireLock(while child holds) = %v, want ErrAlreadyRunning", err)
	}
	var runningErr *AlreadyRunningError
	if !errors.As(err, &runningErr) || runningErr.PID != childPID || runningErr.Path != lockPath {
		stop()
		t.Fatalf("AlreadyRunningError = %+v (err=%v), want PID=%d Path=%q", runningErr, err, childPID, lockPath)
	}

	// Killing the holder releases the kernel flock automatically.
	stop()

	lock, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock(after child exit) = %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
}

func TestAcquireLockEmptyPath(t *testing.T) {
	if _, err := AcquireLock(""); err == nil {
		t.Fatal("AcquireLock(\"\") succeeded, want error")
	}
	if _, err := AcquireSharedLock(""); err == nil {
		t.Fatal("AcquireSharedLock(\"\") succeeded, want error")
	}
	if _, _, err := InspectLock("  "); err == nil {
		t.Fatal("InspectLock(\"  \") succeeded, want error")
	}
}

func TestAcquireSharedLockInProcess(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "nested", "shared.lock")

	// A previous cleanly closed exclusive lock must not leave a stale PID.
	prev, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("initial AcquireLock() = %v", err)
	}
	if err := prev.Close(); err != nil {
		t.Fatalf("initial Close() = %v", err)
	}

	s1, err := AcquireSharedLock(lockPath)
	if err != nil {
		t.Fatalf("first AcquireSharedLock() = %v", err)
	}
	s2, err := AcquireSharedLock(lockPath)
	if err != nil {
		_ = s1.Close()
		t.Fatalf("second AcquireSharedLock() = %v", err)
	}

	// Exclusive lock is blocked while shared locks are held, with no stale PID.
	_, err = AcquireLock(lockPath)
	if !errors.Is(err, ErrAlreadyRunning) {
		_ = s2.Close()
		_ = s1.Close()
		t.Fatalf("AcquireLock(while shared held) = %v, want ErrAlreadyRunning", err)
	}
	var runningErr *AlreadyRunningError
	if !errors.As(err, &runningErr) || runningErr.PID != 0 || runningErr.Path != lockPath {
		_ = s2.Close()
		_ = s1.Close()
		t.Fatalf("AlreadyRunningError = %+v, want PID=0 Path=%q", runningErr, lockPath)
	}

	// InspectLock reports held while shared locks remain.
	pid, held, err := InspectLock(lockPath)
	if err != nil || !held || pid != 0 {
		_ = s2.Close()
		_ = s1.Close()
		t.Fatalf("InspectLock(shared) = (%d, %v, %v), want (0, true, nil)", pid, held, err)
	}

	// Closing only one shared lock still blocks exclusive acquisition.
	if err := s1.Close(); err != nil {
		_ = s2.Close()
		t.Fatalf("s1.Close() = %v", err)
	}
	if _, err := AcquireLock(lockPath); !errors.Is(err, ErrAlreadyRunning) {
		_ = s2.Close()
		t.Fatalf("AcquireLock(after one shared close) = %v, want ErrAlreadyRunning", err)
	}

	// Closing the last shared lock frees exclusive acquisition.
	if err := s2.Close(); err != nil {
		t.Fatalf("s2.Close() = %v", err)
	}
	ex, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock(after all shared closed) = %v", err)
	}
	// Shared lock is blocked while exclusive lock is held, reporting holder PID.
	_, err = AcquireSharedLock(lockPath)
	if !errors.Is(err, ErrAlreadyRunning) {
		_ = ex.Close()
		t.Fatalf("AcquireSharedLock(while exclusive held) = %v, want ErrAlreadyRunning", err)
	}
	if !errors.As(err, &runningErr) || runningErr.PID != os.Getpid() || runningErr.Path != lockPath {
		_ = ex.Close()
		t.Fatalf("AlreadyRunningError = %+v, want PID=%d Path=%q", runningErr, os.Getpid(), lockPath)
	}
	if err := ex.Close(); err != nil {
		t.Fatalf("ex.Close() = %v", err)
	}
}

func TestAcquireSharedLockAcrossProcesses(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "shared.lock")

	// Cleanly released exclusive lock leaves no stale PID for later shared holders.
	prev, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock() = %v", err)
	}
	if err := prev.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}

	_, stopShared := startLockChildMode(t, lockPath, true)

	// Another shared lock succeeds across processes.
	s, err := AcquireSharedLock(lockPath)
	if err != nil {
		stopShared()
		t.Fatalf("AcquireSharedLock(while child holds shared) = %v", err)
	}
	if err := s.Close(); err != nil {
		stopShared()
		t.Fatalf("s.Close() = %v", err)
	}

	// Exclusive lock is blocked across processes while child holds shared lock.
	_, err = AcquireLock(lockPath)
	if !errors.Is(err, ErrAlreadyRunning) {
		stopShared()
		t.Fatalf("AcquireLock(while child holds shared) = %v, want ErrAlreadyRunning", err)
	}
	var runningErr *AlreadyRunningError
	if !errors.As(err, &runningErr) || runningErr.PID != 0 || runningErr.Path != lockPath {
		stopShared()
		t.Fatalf("AlreadyRunningError = %+v, want PID=0 Path=%q", runningErr, lockPath)
	}
	stopShared()

	// Exclusive child blocks AcquireSharedLock and reports child PID.
	childPID, stopEx := startLockChild(t, lockPath)
	_, err = AcquireSharedLock(lockPath)
	if !errors.Is(err, ErrAlreadyRunning) {
		stopEx()
		t.Fatalf("AcquireSharedLock(while child holds exclusive) = %v, want ErrAlreadyRunning", err)
	}
	if !errors.As(err, &runningErr) || runningErr.PID != childPID || runningErr.Path != lockPath {
		stopEx()
		t.Fatalf("AlreadyRunningError = %+v, want PID=%d Path=%q", runningErr, childPID, lockPath)
	}
	stopEx()

	s2, err := AcquireSharedLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireSharedLock(after child exit) = %v", err)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("s2.Close() = %v", err)
	}
}
