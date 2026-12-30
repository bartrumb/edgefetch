//go:build linux

// Package priv implements irreversible root privilege dropping and pre-drop secret file lockdown on Linux containers.
// At startup (while still UID 0), LockDownSecretPaths enforces 0600 root:root on /data/options.json and 0700 root:root
// on /data; then DropRoot invokes PR_SET_NO_NEW_PRIVS + Setgroups([]) + Setgid(65532) + Setuid(65532) + PR_SET_DUMPABLE(0)
// across all Go runtime OS threads (AllThreadsSyscall6) before any network socket opens or Chromium subprocess spawns,
// guaranteeing VFS DAC blocks UID 65532 (and all child processes) from reading /data/options.json and marking
// /proc/<pid>/environ + /proc/<pid>/mem non-dumpable (`Dumpable: 0`) on every Linux kernel.
package priv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	nonrootUID     = 65532
	prSetDumpable  = 4  // Linux <sys/prctl.h> PR_SET_DUMPABLE
	prSetNoNewPriv = 38 // Linux <sys/prctl.h> PR_SET_NO_NEW_PRIVS
)

// LockDownSecretPaths restricts `/data` (`0700` owned by `0:0`) first and then restricts secret configuration files
// (such as Home Assistant `/data/options.json`, `0600` owned by `0:0`) while the process is still UID 0, right before
// DropRoot(). Uses `O_NOFOLLOW|O_CLOEXEC|O_NONBLOCK` + `Fstat` + `Fchown`/`Fchmod` on the opened file descriptor so
// concurrent symlink swaps or hardlinks (`nlink > 1`) can never redirect ownership or mode changes onto another inode.
func LockDownSecretPaths(paths ...string) error {
	return lockDownSecretPathsWith(os.Geteuid(), "/data", nil, nil, paths...)
}

// LockDownSecretPathsStrict enforces LockDownSecretPaths and returns any symlink, hardlink, or permission-lockdown error.
func LockDownSecretPathsStrict(paths ...string) error {
	return LockDownSecretPaths(paths...)
}

func openNoFollowSecretFD(clean string, dirOnly bool) (int, syscall.Stat_t, bool, error) {
	var st syscall.Stat_t
	flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
	if dirOnly {
		flags |= syscall.O_DIRECTORY
	}
	fd, err := syscall.Open(clean, flags, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return -1, st, false, nil
		}
		if errors.Is(err, syscall.ELOOP) {
			if dirOnly {
				return -1, st, false, fmt.Errorf("refusing symlink secret directory %s: %w", clean, err)
			}
			return -1, st, false, fmt.Errorf("refusing symlink secret path %s: %w", clean, err)
		}
		if dirOnly && errors.Is(err, syscall.ENOTDIR) {
			// Distinguish symlink vs regular file at dataDir when O_DIRECTORY|O_NOFOLLOW returns ENOTDIR on Linux.
			if lst, lErr := os.Lstat(clean); lErr == nil && lst.Mode()&os.ModeSymlink != 0 {
				return -1, st, false, fmt.Errorf("refusing symlink secret directory %s", clean)
			}
			return -1, st, false, fmt.Errorf("secret path %s is not a directory: %w", clean, err)
		}
		return -1, st, false, fmt.Errorf("open %s: %w", clean, err)
	}
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return -1, st, false, fmt.Errorf("fstat %s: %w", clean, err)
	}
	ftype := st.Mode & syscall.S_IFMT
	if dirOnly {
		if ftype != syscall.S_IFDIR {
			_ = syscall.Close(fd)
			return -1, st, false, fmt.Errorf("secret path %s is not a directory", clean)
		}
	} else {
		if ftype != syscall.S_IFREG && ftype != syscall.S_IFDIR {
			_ = syscall.Close(fd)
			return -1, st, false, fmt.Errorf("refusing non-regular secret path %s (mode=0%o)", clean, st.Mode)
		}
		if ftype == syscall.S_IFREG && st.Nlink > 1 {
			_ = syscall.Close(fd)
			return -1, st, false, fmt.Errorf("refusing hardlinked secret path %s (nlink=%d)", clean, st.Nlink)
		}
	}
	return fd, st, true, nil
}

func lockDownFD(
	clean string,
	fd int,
	st syscall.Stat_t,
	mode os.FileMode,
	chownFn func(string, int, int) error,
	chmodFn func(string, os.FileMode) error,
) error {
	return lockDownFDWithOwner(clean, fd, st, 0, 0, mode, chownFn, chmodFn)
}

func lockDownFDWithOwner(
	clean string,
	fd int,
	st syscall.Stat_t,
	uid int,
	gid int,
	mode os.FileMode,
	chownFn func(string, int, int) error,
	chmodFn func(string, os.FileMode) error,
) error {
	if chownFn != nil {
		if err := chownFn(clean, uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", clean, err)
		}
	} else {
		if err := syscall.Fchown(fd, uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", clean, err)
		}
	}
	if chmodFn != nil {
		if err := chmodFn(clean, mode); err != nil {
			return fmt.Errorf("chmod %s: %w", clean, err)
		}
	} else {
		if err := syscall.Fchmod(fd, uint32(mode.Perm())); err != nil {
			return fmt.Errorf("chmod %s: %w", clean, err)
		}
	}
	var after syscall.Stat_t
	if err := syscall.Lstat(clean, &after); err != nil {
		return fmt.Errorf("verify lstat %s: %w", clean, err)
	}
	if (after.Mode&syscall.S_IFMT) == syscall.S_IFLNK || after.Dev != st.Dev || after.Ino != st.Ino {
		return fmt.Errorf("secret path %s was replaced during lockdown", clean)
	}
	return nil
}

// PrepareHubDataDir grants non-root GID 65532 traverse-only (`0710` `0:65532`) access on `dataDir` (`/data`)
// while keeping `/data/options.json` unreadable (`0600` `0:0`), and ensures `hubDir` (`/data/hub`) exists as a
// real non-symlink directory (`0700`) owned by `65532:65532` before `DropRoot()`.
func PrepareHubDataDir(dataDir, hubDir string) error {
	return prepareHubDataDirWith(os.Geteuid(), dataDir, hubDir, nil, nil)
}

func ensureNonSymlinkDir(clean string) error {
	lst, err := os.Lstat(clean)
	if err == nil {
		if lst.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink hub data directory %s", clean)
		}
		if !lst.IsDir() {
			return fmt.Errorf("hub data path %s is not a directory", clean)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat %s: %w", clean, err)
	}
	if err := os.MkdirAll(clean, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", clean, err)
	}
	return nil
}

func chownRootOwnedChildren(
	dir string,
	chownFn func(string, int, int) error,
	chmodFn func(string, os.FileMode) error,
) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("readdir %s: %w", dir, err)
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		var cst syscall.Stat_t
		if err := syscall.Lstat(child, &cst); err != nil {
			return fmt.Errorf("lstat %s: %w", child, err)
		}
		cType := cst.Mode & syscall.S_IFMT
		if cType == syscall.S_IFLNK {
			return fmt.Errorf("refusing symlink in hub data directory %s", child)
		}
		if cType == syscall.S_IFDIR {
			if uint32(cst.Uid) == 0 {
				if err := chownRootOwnedChildren(child, chownFn, chmodFn); err != nil {
					return err
				}
				cfd, openSt, exists, oErr := openNoFollowSecretFD(child, true)
				if oErr != nil {
					return oErr
				}
				if exists {
					lErr := lockDownFDWithOwner(child, cfd, openSt, nonrootUID, nonrootUID, 0o700, chownFn, chmodFn)
					_ = syscall.Close(cfd)
					if lErr != nil {
						return lErr
					}
				}
			}
			continue
		}
		if cType == syscall.S_IFREG && uint32(cst.Uid) == 0 {
			cfd, openSt, exists, oErr := openNoFollowSecretFD(child, false)
			if oErr != nil {
				return oErr
			}
			if exists {
				lErr := lockDownFDWithOwner(child, cfd, openSt, nonrootUID, nonrootUID, 0o600, chownFn, chmodFn)
				_ = syscall.Close(cfd)
				if lErr != nil {
					return lErr
				}
			}
		}
	}
	return nil
}

func prepareHubDataDirWith(
	euid int,
	dataDir string,
	hubDir string,
	chownFn func(string, int, int) error,
	chmodFn func(string, os.FileMode) error,
) error {
	if strings.TrimSpace(hubDir) == "" {
		return errors.New("hub data directory must not be empty")
	}
	cleanHub := filepath.Clean(hubDir)
	if euid != 0 {
		return ensureNonSymlinkDir(cleanHub)
	}

	if strings.TrimSpace(dataDir) != "" {
		cleanData := filepath.Clean(dataDir)
		fd, st, exists, err := openNoFollowSecretFD(cleanData, true)
		if err != nil {
			return err
		}
		if exists {
			lErr := lockDownFDWithOwner(cleanData, fd, st, 0, nonrootUID, 0o710, chownFn, chmodFn)
			_ = syscall.Close(fd)
			if lErr != nil {
				return lErr
			}
		}
	}

	var hst syscall.Stat_t
	err := syscall.Lstat(cleanHub, &hst)
	if errors.Is(err, syscall.ENOENT) {
		if mErr := syscall.Mkdir(cleanHub, 0o700); mErr != nil {
			return fmt.Errorf("mkdir %s: %w", cleanHub, mErr)
		}
		hfd, openSt, exists, oErr := openNoFollowSecretFD(cleanHub, true)
		if oErr != nil {
			return oErr
		}
		if !exists {
			return fmt.Errorf("hub data directory %s vanished after mkdir", cleanHub)
		}
		lErr := lockDownFDWithOwner(cleanHub, hfd, openSt, nonrootUID, nonrootUID, 0o700, chownFn, chmodFn)
		_ = syscall.Close(hfd)
		if lErr != nil {
			return lErr
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("lstat %s: %w", cleanHub, err)
	}
	ftype := hst.Mode & syscall.S_IFMT
	if ftype == syscall.S_IFLNK {
		return fmt.Errorf("refusing symlink hub data directory %s", cleanHub)
	}
	if ftype != syscall.S_IFDIR {
		return fmt.Errorf("hub data path %s is not a directory", cleanHub)
	}
	if uint32(hst.Uid) == nonrootUID {
		// Already owned by 65532: do not open as UID 0 because AppArmor denies CAP_DAC_OVERRIDE.
		if uint32(hst.Gid) != nonrootUID {
			if chownFn != nil {
				if cErr := chownFn(cleanHub, nonrootUID, nonrootUID); cErr != nil {
					return fmt.Errorf("chown %s: %w", cleanHub, cErr)
				}
			} else if cErr := syscall.Lchown(cleanHub, nonrootUID, nonrootUID); cErr != nil {
				return fmt.Errorf("chown %s: %w", cleanHub, cErr)
			}
		}
		if hst.Mode&0o777 != 0o700 {
			if chmodFn != nil {
				if cErr := chmodFn(cleanHub, 0o700); cErr != nil {
					return fmt.Errorf("chmod %s: %w", cleanHub, cErr)
				}
			} else if cErr := os.Chmod(cleanHub, 0o700); cErr != nil {
				return fmt.Errorf("chmod %s: %w", cleanHub, cErr)
			}
		}
		return nil
	}

	if uint32(hst.Uid) == 0 {
		if cErr := chownRootOwnedChildren(cleanHub, chownFn, chmodFn); cErr != nil {
			return cErr
		}
	}
	hfd, openSt, exists, oErr := openNoFollowSecretFD(cleanHub, true)
	if oErr != nil {
		return oErr
	}
	if !exists {
		return fmt.Errorf("hub data directory %s vanished before lockdown", cleanHub)
	}
	lErr := lockDownFDWithOwner(cleanHub, hfd, openSt, nonrootUID, nonrootUID, 0o700, chownFn, chmodFn)
	_ = syscall.Close(hfd)
	return lErr
}

func lockDownSecretPathsWith(
	euid int,
	dataDir string,
	chownFn func(string, int, int) error,
	chmodFn func(string, os.FileMode) error,
	paths ...string,
) error {
	if euid != 0 {
		return nil
	}
	if dataDir != "" {
		cleanData := filepath.Clean(dataDir)
		dataPrefix := cleanData
		if !strings.HasSuffix(dataPrefix, string(filepath.Separator)) {
			dataPrefix += string(filepath.Separator)
		}
		needDataDirLock := false
		for _, raw := range paths {
			if raw == "" {
				continue
			}
			clean := filepath.Clean(raw)
			if clean != cleanData && !strings.HasPrefix(clean, dataPrefix) {
				continue
			}
			if _, lErr := os.Lstat(clean); lErr == nil || !errors.Is(lErr, os.ErrNotExist) {
				needDataDirLock = true
				break
			}
		}
		if needDataDirLock {
			fd, st, exists, err := openNoFollowSecretFD(cleanData, true)
			if err != nil {
				return err
			}
			if exists {
				err := lockDownFD(cleanData, fd, st, 0o700, chownFn, chmodFn)
				_ = syscall.Close(fd)
				if err != nil {
					return err
				}
			}
		}
	}

	for _, raw := range paths {
		if raw == "" {
			continue
		}
		clean := filepath.Clean(raw)
		if dataDir != "" && clean == filepath.Clean(dataDir) {
			continue
		}
		fd, st, exists, err := openNoFollowSecretFD(clean, false)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		mode := os.FileMode(0o600)
		if (st.Mode & syscall.S_IFMT) == syscall.S_IFDIR {
			mode = 0o700
		}
		lErr := lockDownFD(clean, fd, st, mode, chownFn, chmodFn)
		_ = syscall.Close(fd)
		if lErr != nil {
			return lErr
		}
	}
	return nil
}

type privDeps struct {
	geteuid         func() int
	getuid          func() int
	getegid         func() int
	getgid          func() int
	getgroups       func() ([]int, error)
	setNoNewPrivs   func() syscall.Errno
	setgroups       func([]int) error
	setgid          func(int) error
	setuid          func(int) error
	setDumpableZero func() syscall.Errno
}

// DropRoot permanently transitions UID/GID 0 down to unprivileged `65532:65532` (`nonroot`), sets `NO_NEW_PRIVS`,
// and marks the process non-dumpable (`PR_SET_DUMPABLE=0`).
func DropRoot() error {
	return dropRootWith(privDeps{
		geteuid:   os.Geteuid,
		getuid:    os.Getuid,
		getegid:   os.Getegid,
		getgid:    os.Getgid,
		getgroups: os.Getgroups,
		setNoNewPrivs: func() syscall.Errno {
			_, _, errno := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, prSetNoNewPriv, 1, 0, 0, 0, 0)
			return errno
		},
		setgroups: syscall.Setgroups,
		setgid:    syscall.Setgid,
		setuid:    syscall.Setuid,
		setDumpableZero: func() syscall.Errno {
			_, _, errno := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, prSetDumpable, 0, 0, 0, 0, 0)
			return errno
		},
	})
}

func dropRootWith(d privDeps) error {
	if d.geteuid() != 0 && d.getuid() != 0 {
		if d.getegid() == 0 || d.getgid() == 0 {
			return errors.New("refusing to run as non-root UID with root GID/EGID 0")
		}
		groups, gErr := d.getgroups()
		if gErr != nil {
			return fmt.Errorf("verify supplementary groups: %w", gErr)
		}
		for _, g := range groups {
			if g == 0 {
				return errors.New("refusing to run as non-root UID with supplementary group 0")
			}
		}
		// Best-effort hardening when started directly as unprivileged UID (e.g. USER 65532 or su-exec 65532:65532);
		// ignores ENOTSUP/EOPNOTSUPP when running under `go test -race` (CGO_ENABLED=1).
		if errno := d.setNoNewPrivs(); errno != 0 && errno != syscall.ENOTSUP && errno != syscall.EOPNOTSUPP {
			return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
		}
		if errno := d.setDumpableZero(); errno != 0 && errno != syscall.ENOTSUP && errno != syscall.EOPNOTSUPP {
			return fmt.Errorf("prctl(PR_SET_DUMPABLE): %w", errno)
		}
		return nil
	}
	// Prevent any future `execve` across ALL Go runtime OS threads from gaining privileges via setuid/file-cap bits.
	// Note: Linux kernel `prctl(PR_SET_NO_NEW_PRIVS)` requires arg3..arg5 == 0 (`AllThreadsSyscall6`).
	if errno := d.setNoNewPrivs(); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
	}
	// Clear supplementary root groups BEFORE dropping GID/UID (once UID is non-zero, `setgroups` is no longer permitted).
	if err := d.setgroups([]int{}); err != nil {
		return fmt.Errorf("setgroups([]): %w", err)
	}
	if err := d.setgid(nonrootUID); err != nil {
		return fmt.Errorf("setgid(%d): %w", nonrootUID, err)
	}
	if err := d.setuid(nonrootUID); err != nil {
		return fmt.Errorf("setuid(%d): %w", nonrootUID, err)
	}
	// Apply PR_SET_DUMPABLE=0 AFTER setgid/setuid because Linux commit_creds resets mm->dumpable to fs.suid_dumpable
	// during UID/GID transitions (which may be 2 on hosts with apport/coredumpd).
	if errno := d.setDumpableZero(); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_DUMPABLE): %w", errno)
	}
	if d.geteuid() != nonrootUID || d.getuid() != nonrootUID || d.getegid() != nonrootUID || d.getgid() != nonrootUID {
		return errors.New("privilege drop verification failed: uid/euid/gid/egid did not transition to 65532")
	}
	if groups, gErr := d.getgroups(); gErr != nil {
		return fmt.Errorf("verify supplementary groups: %w", gErr)
	} else {
		for _, g := range groups {
			if g == 0 {
				return errors.New("privilege drop verification failed: supplementary group 0 still present")
			}
		}
	}
	return nil
}
