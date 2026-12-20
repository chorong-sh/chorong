package service

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// ErrAlreadyRunning is returned by AcquireLock and AcquireSharedLock when
// another instance holds a conflicting advisory lock on the lock file.
var ErrAlreadyRunning = errors.New("already running")

// AlreadyRunningError reports that an instance lock is already held, carrying
// the lock file path and recorded holder PID when readable.
type AlreadyRunningError struct {
	Path string
	PID  int
}

func (e *AlreadyRunningError) Error() string {
	if e == nil {
		return ErrAlreadyRunning.Error()
	}
	if e.PID > 0 {
		return fmt.Sprintf("%s (pid %d, lock %s)", ErrAlreadyRunning.Error(), e.PID, e.Path)
	}
	return fmt.Sprintf("%s (lock %s)", ErrAlreadyRunning.Error(), e.Path)
}

// Unwrap returns ErrAlreadyRunning so errors.Is(err, ErrAlreadyRunning) is true.
func (*AlreadyRunningError) Unwrap() error { return ErrAlreadyRunning }

type heldLockState struct {
	exclusivePID int
	sharedCount  int
}

// heldLocks guards against conflicting lock acquisitions within the same
// process even on filesystems where advisory flock semantics are per-process.
var (
	heldLocksMu sync.Mutex
	heldLocks   = map[string]heldLockState{}
)

// InstanceLock holds a non-blocking advisory flock (exclusive or shared) on a
// lock file.
type InstanceLock struct {
	mu     sync.Mutex
	path   string
	key    string
	shared bool
	file   *os.File
}

// Path returns the lock file path.
func (l *InstanceLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// AcquireLock takes a non-blocking exclusive advisory flock on path, creating
// parent directories as needed, and writes the current PID into the file.
// When another instance already holds an exclusive or shared lock, it returns
// an *AlreadyRunningError wrapping ErrAlreadyRunning with the holder PID (when
// readable) and lock path.
func AcquireLock(path string) (*InstanceLock, error) {
	return acquireLock(path, false)
}

// AcquireSharedLock takes a non-blocking shared advisory flock on path,
// creating parent directories as needed. Multiple shared holders may hold the
// lock concurrently, while an exclusive holder conflicts with both shared and
// exclusive acquisitions. When an exclusive holder holds the lock, it returns
// an *AlreadyRunningError wrapping ErrAlreadyRunning with the holder PID (when
// readable) and lock path.
func AcquireSharedLock(path string) (*InstanceLock, error) {
	return acquireLock(path, true)
}

func acquireLock(path string, shared bool) (*InstanceLock, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("lock path must not be empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	key := canonicalLockKey(path)

	heldLocksMu.Lock()
	st := heldLocks[key]
	if shared {
		if st.exclusivePID > 0 {
			heldLocksMu.Unlock()
			return nil, &AlreadyRunningError{Path: path, PID: st.exclusivePID}
		}
		st.sharedCount++
	} else {
		if st.exclusivePID > 0 || st.sharedCount > 0 {
			heldLocksMu.Unlock()
			return nil, &AlreadyRunningError{Path: path, PID: st.exclusivePID}
		}
		st.exclusivePID = os.Getpid()
	}
	heldLocks[key] = st
	heldLocksMu.Unlock()

	releaseInProc := func() {
		heldLocksMu.Lock()
		cur := heldLocks[key]
		if shared {
			if cur.sharedCount > 0 {
				cur.sharedCount--
			}
		} else {
			cur.exclusivePID = 0
		}
		if cur.exclusivePID == 0 && cur.sharedCount == 0 {
			delete(heldLocks, key)
		} else {
			heldLocks[key] = cur
		}
		heldLocksMu.Unlock()
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // lock path chosen by caller
	if err != nil {
		releaseInProc()
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	how := unix.LOCK_EX
	if shared {
		how = unix.LOCK_SH
	}
	got, err := tryFlock(f, how)
	if err != nil {
		_ = f.Close()
		releaseInProc()
		return nil, err
	}
	if !got {
		pid := readLockPIDFromFile(f)
		_ = f.Close()
		releaseInProc()
		return nil, &AlreadyRunningError{Path: path, PID: pid}
	}
	if !shared {
		if err := writeLockPID(f, os.Getpid()); err != nil {
			_ = unix.Flock(int(f.Fd()), unix.LOCK_UN) //nolint:gosec // G115: file descriptor fits in int
			_ = f.Close()
			releaseInProc()
			return nil, err
		}
	}
	return &InstanceLock{
		path:   path,
		key:    key,
		shared: shared,
		file:   f,
	}, nil
}

// Close releases the advisory flock and closes the underlying file descriptor.
// Close is safe to call on a nil receiver or more than once.
func (l *InstanceLock) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	f := l.file
	key := l.key
	path := l.path
	shared := l.shared
	l.file = nil
	l.mu.Unlock()
	if f == nil {
		return nil
	}
	if !shared {
		_ = f.Truncate(0)
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN) //nolint:gosec // G115: file descriptor fits in int
	err := f.Close()
	heldLocksMu.Lock()
	cur := heldLocks[key]
	if shared {
		if cur.sharedCount > 0 {
			cur.sharedCount--
		}
	} else {
		cur.exclusivePID = 0
	}
	if cur.exclusivePID == 0 && cur.sharedCount == 0 {
		delete(heldLocks, key)
	} else {
		heldLocks[key] = cur
	}
	heldLocksMu.Unlock()
	if err != nil {
		return fmt.Errorf("close lock %s: %w", path, err)
	}
	return nil
}

// InspectLock reports whether path is currently locked by an active holder and
// the PID recorded in the lock file (0 when missing, empty, shared, or unreadable).
// A missing lock file reports (0, false, nil).
func InspectLock(path string) (pid int, held bool, err error) {
	if strings.TrimSpace(path) == "" {
		return 0, false, errors.New("lock path must not be empty")
	}
	key := canonicalLockKey(path)
	heldLocksMu.Lock()
	if st, ok := heldLocks[key]; ok {
		if st.exclusivePID > 0 {
			heldLocksMu.Unlock()
			return st.exclusivePID, true, nil
		}
		if st.sharedCount > 0 {
			heldLocksMu.Unlock()
			return 0, true, nil
		}
	}
	heldLocksMu.Unlock()

	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // lock path chosen by caller
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("open lock %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	got, err := tryFlock(f, unix.LOCK_EX)
	if err != nil {
		return 0, false, err
	}
	if got {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN) //nolint:gosec // G115: file descriptor fits in int
		return 0, false, nil
	}
	return readLockPIDFromFile(f), true, nil
}

func tryFlock(f *os.File, how int) (bool, error) {
	for {
		err := unix.Flock(int(f.Fd()), how|unix.LOCK_NB) //nolint:gosec // G115: file descriptor fits in int
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN):
			return false, nil
		case errors.Is(err, unix.EINTR):
			continue
		default:
			return false, fmt.Errorf("flock %s: %w", f.Name(), err)
		}
	}
}

func writeLockPID(f *os.File, pid int) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek lock %s: %w", f.Name(), err)
	}
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("truncate lock %s: %w", f.Name(), err)
	}
	if _, err := f.WriteString(strconv.Itoa(pid) + "\n"); err != nil {
		return fmt.Errorf("write lock pid %s: %w", f.Name(), err)
	}
	return nil
}

func readLockPIDFromFile(f *os.File) int {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func canonicalLockKey(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	dir := filepath.Dir(abs)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolved, filepath.Base(abs))
	}
	return filepath.Clean(abs)
}
