package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	ExecModeAuto     = "auto"
	ExecModeBwrap    = "bwrap"
	ExecModeLandlock = "landlock"
	ExecModeOff      = "off"

	BackendBwrap    = "bwrap"
	BackendLandlock = "landlock"
	BackendOff      = "off"

	landlockHelperFlag = "--lazzerex-sandbox-exec"
)

type Executor struct {
	Backend     string
	BwrapPath   string
	LandlockABI int
	Warning     string
	SelfExe     string
}

func (e Executor) ActiveBackend() string {
	if e.Backend == "" {
		return BackendOff
	}
	return e.Backend
}

func DetectExecutor(mode string) (Executor, error) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized == "" {
		normalized = ExecModeAuto
	}

	switch normalized {
	case ExecModeOff:
		return Executor{
			Backend: BackendOff,
			Warning: "run_command sandbox disabled (AGENT_SANDBOX=off)",
		}, nil

	case ExecModeBwrap:
		bwrapPath, err := probeBwrap()
		if err != nil {
			return Executor{}, fmt.Errorf("bwrap sandbox unavailable: %w", err)
		}
		return Executor{Backend: BackendBwrap, BwrapPath: bwrapPath}, nil

	case ExecModeLandlock:
		abi, err := probeLandlock()
		if err != nil {
			return Executor{}, fmt.Errorf("landlock sandbox unavailable: %w", err)
		}
		return Executor{Backend: BackendLandlock, LandlockABI: abi}, nil

	case ExecModeAuto:
		if bwrapPath, err := probeBwrap(); err == nil {
			return Executor{Backend: BackendBwrap, BwrapPath: bwrapPath}, nil
		}
		if abi, err := probeLandlock(); err == nil {
			return Executor{Backend: BackendLandlock, LandlockABI: abi}, nil
		}
		return Executor{
			Backend: BackendOff,
			Warning: "no Linux sandbox available (bwrap and Landlock unavailable); run_command is unsandboxed",
		}, nil

	default:
		return Executor{}, fmt.Errorf("invalid sandbox mode %q (expected auto, bwrap, landlock, or off)", mode)
	}
}

func probeBwrap() (string, error) {
	bwrapPath, err := exec.LookPath("bwrap")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := []string{
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/bin", "/bin",
		"--ro-bind-try", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--unshare-all",
		"--die-with-parent",
		"--",
		"/bin/sh", "-c", "true",
	}
	if out, err := exec.CommandContext(ctx, bwrapPath, args...).CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return bwrapPath, nil
}

func probeLandlock() (int, error) {
	abi, _, errno := unix.Syscall(
		unix.SYS_LANDLOCK_CREATE_RULESET,
		0,
		0,
		unix.LANDLOCK_CREATE_RULESET_VERSION,
	)
	if errno != 0 {
		return 0, errno
	}
	if abi < 1 {
		return 0, errors.New("unsupported landlock ABI version")
	}
	if _, err := os.Executable(); err != nil {
		return 0, err
	}
	return int(abi), nil
}

func (e Executor) Command(ctx context.Context, realRoot, command string, env []string) (*exec.Cmd, func(), error) {
	noop := func() {}
	switch e.ActiveBackend() {
	case BackendBwrap:
		bwrapPath := e.BwrapPath
		if bwrapPath == "" {
			var err error
			bwrapPath, err = exec.LookPath("bwrap")
			if err != nil {
				return nil, noop, fmt.Errorf("locate bwrap: %w", err)
			}
		}
		cmd := exec.CommandContext(ctx, bwrapPath, bwrapArgs(realRoot, command)...)
		cmd.Dir = realRoot
		cmd.Env = env
		return cmd, noop, nil

	case BackendLandlock:
		return e.landlockCommand(ctx, realRoot, command, env)

	default:
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = realRoot
		cmd.Env = env
		return cmd, noop, nil
	}
}

func bwrapArgs(realRoot, command string) []string {
	args := []string{
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/bin", "/bin",
		"--ro-bind-try", "/sbin", "/sbin",
		"--ro-bind-try", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/etc/alternatives", "/etc/alternatives",
		"--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--ro-bind-try", "/etc/ld.so.conf", "/etc/ld.so.conf",
		"--ro-bind-try", "/etc/ld.so.conf.d", "/etc/ld.so.conf.d",
		"--ro-bind-try", "/etc/ssl", "/etc/ssl",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--bind", realRoot, realRoot,
	}
	args = appendMaskedEnvArgs(realRoot, args)
	return append(args,
		"--chdir", realRoot,
		"--unshare-all",
		"--die-with-parent",
		"--setenv", "HOME", "/tmp",
		"--setenv", "TMPDIR", "/tmp",
		"--",
		"/bin/sh", "-c", command,
	)
}

func appendMaskedEnvArgs(realRoot string, args []string) []string {
	_ = filepath.WalkDir(realRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		name := strings.ToLower(d.Name())
		if d.IsDir() {
			if name == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".env" || strings.HasPrefix(name, ".env.") {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
		return nil
	})
	return args
}

func (e Executor) landlockCommand(ctx context.Context, realRoot, command string, env []string) (*exec.Cmd, func(), error) {
	noop := func() {}
	selfExe := e.SelfExe
	if selfExe == "" {
		var err error
		selfExe, err = os.Executable()
		if err != nil {
			return nil, noop, fmt.Errorf("resolve executable: %w", err)
		}
	}
	tmpDir, err := os.MkdirTemp("", "lazzerex-sbx-*")
	if err != nil {
		return nil, noop, fmt.Errorf("create sandbox temp dir: %w", err)
	}
	if resolvedTmp, evalErr := filepath.EvalSymlinks(tmpDir); evalErr == nil {
		tmpDir = resolvedTmp
	}
	cleanup := func() {
		_ = os.RemoveAll(tmpDir)
	}
	cmd := exec.CommandContext(ctx, selfExe, landlockHelperFlag, realRoot, tmpDir, command)
	cmd.Dir = realRoot
	cmd.Env = overrideEnv(env, map[string]string{
		"HOME":   tmpDir,
		"TMPDIR": tmpDir,
	})
	return cmd, cleanup, nil
}

func overrideEnv(env []string, overrides map[string]string) []string {
	out := make([]string, 0, len(env)+len(overrides))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[key]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func MaybeRunLandlockHelper(args []string) bool {
	if len(args) != 5 || args[1] != landlockHelperFlag {
		return false
	}
	if err := execLandlockChild(args[2], args[3], args[4]); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox error: %v\n", err)
		os.Exit(126)
	}
	return true
}

func execLandlockChild(realRoot, tmpDir, command string) error {
	runtime.LockOSThread()
	if err := applyLandlock(realRoot, tmpDir); err != nil {
		return err
	}
	if err := unix.Chdir(realRoot); err != nil {
		return fmt.Errorf("chdir %q: %w", realRoot, err)
	}
	return unix.Exec("/bin/sh", []string{"/bin/sh", "-c", command}, os.Environ())
}

func landlockAccessMasks(abi int) (uint64, uint64, uint64, uint64) {
	fsFileRead := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE)
	fsDirRead := fsFileRead | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fsFileWrite := uint64(unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
	if abi >= 3 {
		fsFileWrite |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	fsDirWrite := fsFileWrite |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	if abi >= 2 {
		fsDirWrite |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	return fsFileRead, fsDirRead, fsFileWrite, fsDirWrite
}

func applyLandlock(realRoot, tmpDir string) error {
	abi, err := probeLandlock()
	if err != nil {
		return err
	}
	fsFileRead, fsDirRead, fsFileWrite, fsDirWrite := landlockAccessMasks(abi)
	rulesetAttr := unix.LandlockRulesetAttr{
		Access_fs: fsDirRead | fsDirWrite,
	}
	if abi >= 4 {
		rulesetAttr.Access_net = unix.LANDLOCK_ACCESS_NET_CONNECT_TCP | unix.LANDLOCK_ACCESS_NET_BIND_TCP
	}
	if abi >= 6 {
		rulesetAttr.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
	}

	r1, _, errno := unix.Syscall(
		unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&rulesetAttr)),
		unsafe.Sizeof(rulesetAttr),
		0,
	)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	rulesetFd := int(r1)
	defer unix.Close(rulesetFd)

	roPaths := []string{
		"/usr", "/bin", "/sbin", "/lib", "/lib64",
		"/etc/alternatives", "/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/ld.so.conf.d",
		"/etc/ssl", "/etc/passwd", "/etc/group",
		"/dev/zero", "/dev/urandom", "/dev/random",
	}
	for _, p := range roPaths {
		if err := addLandlockPathRule(rulesetFd, p, fsDirRead, fsFileRead); err != nil {
			return err
		}
	}
	if err := addLandlockPathRule(rulesetFd, "/dev/null", fsDirRead|fsDirWrite, unix.LANDLOCK_ACCESS_FS_READ_FILE|fsFileWrite); err != nil {
		return err
	}
	for _, p := range []string{realRoot, tmpDir} {
		if err := addLandlockPathRule(rulesetFd, p, fsDirRead|fsDirWrite, fsFileRead|fsFileWrite); err != nil {
			return err
		}
	}

	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl NO_NEW_PRIVS: %w", err)
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(rulesetFd), 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

func addLandlockPathRule(rulesetFd int, path string, dirRights, fileRights uint64) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %q: %w", path, err)
	}
	rights := fileRights
	if info.IsDir() {
		rights = dirRights
	}
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %q: %w", path, err)
	}
	defer unix.Close(fd)

	attr := unix.LandlockPathBeneathAttr{
		Allowed_access: rights,
		Parent_fd:      int32(fd),
	}
	if _, _, errno := unix.Syscall6(
		unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFd),
		unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&attr)),
		0,
		0,
		0,
	); errno != 0 {
		return fmt.Errorf("landlock_add_rule %q: %w", path, errno)
	}
	return nil
}
