package darwin

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/SichangHe/vx/internal/wxcore/model"
)

// CaptureViaRestart, when set, makes key capture quit and relaunch the target
// app so its databases are (re)opened and the key is derived while we are
// attached. This is the reliable path: an already-running app with open
// databases does not re-derive the key just because you view a cached chat.
var CaptureViaRestart bool

// capturePy is an lldb Python breakpoint handler for the system key-derivation
// function. On macOS the target app derives each database's encryption key with
// CCKeyDerivationPBKDF(alg, password=x1, pwLen=x2, salt=x3, saltLen=x4, prf=x5,
// rounds=x6, ...). The database master key is the 32-byte password passed to the
// 256000-round derivation (identical for every database; only the per-file salt
// differs). We log it and auto-continue so the app is never paused.
const capturePy = `import lldb
OUT = "__OUT__"
def on_bp(frame, bp_loc, internal_dict):
    try:
        p = frame.thread.process
        def reg(n):
            return frame.FindRegister(n).GetValueAsUnsigned()
        x1, x4, x6 = reg("x1"), reg("x4"), reg("x6")
        if x4 == 16 and x6 == 256000:
            err = lldb.SBError()
            pw = p.ReadMemory(x1, 32, err)
            if pw is not None:
                with open(OUT, "a") as f:
                    f.write(pw.hex() + "\n")
    except Exception:
        pass
    return False
`

const captureAttach = `settings set interpreter.stop-command-source-on-error false
command script import __PY__
process attach --pid __PID__
breakpoint set -n CCKeyDerivationPBKDF
breakpoint command add -F cap.on_bp 1
continue
`

const captureWaitfor = `settings set interpreter.stop-command-source-on-error false
command script import __PY__
process attach --name __NAME__ --waitfor
breakpoint set -n CCKeyDerivationPBKDF
breakpoint command add -F cap.on_bp 1
continue
`

// writeScripts writes the Python breakpoint handler and an lldb driver (built
// from driverTmpl with the given substitutions) into a fresh temp dir and
// returns the driver path, the capture-output path, and a cleanup func.
func writeScripts(driverTmpl string, subs map[string]string) (drvPath, outPath string, cleanup func(), err error) {
	tmp, err := os.MkdirTemp("", "vxkey")
	if err != nil {
		return "", "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	outPath = filepath.Join(tmp, "cap.txt")
	if err = os.WriteFile(outPath, nil, 0600); err != nil {
		cleanup()
		return "", "", func() {}, err
	}
	pyPath := filepath.Join(tmp, "cap.py")
	if err = os.WriteFile(pyPath, []byte(strings.ReplaceAll(capturePy, "__OUT__", outPath)), 0600); err != nil {
		cleanup()
		return "", "", func() {}, err
	}
	drv := strings.ReplaceAll(driverTmpl, "__PY__", pyPath)
	for k, v := range subs {
		drv = strings.ReplaceAll(drv, k, v)
	}
	drvPath = filepath.Join(tmp, "cap.lldb")
	if err = os.WriteFile(drvPath, []byte(drv), 0600); err != nil {
		cleanup()
		return "", "", func() {}, err
	}
	return drvPath, outPath, cleanup, nil
}

// runLLDB starts `arch -arm64 lldb --batch -s <driver>` (arch -arm64 forces the
// native debugserver, required to attach reliably) and returns the command so
// the caller can kill it when done.
func runLLDB(ctx context.Context, drvPath string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, "arch", "-arm64", "lldb", "--batch", "-s", drvPath)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// pollForKey watches the capture-output file and returns the first 32-byte
// master key (hex) that the validator accepts.
func pollForKey(ctx context.Context, outPath string, validate func([]byte) bool) (string, error) {
	seen := make(map[string]bool)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
			for _, h := range readCandidates(outPath, seen) {
				raw, err := hex.DecodeString(h)
				if err != nil || len(raw) != 32 {
					continue
				}
				if validate(raw) {
					log.Info().Msg("master key captured and validated")
					return h, nil
				}
			}
		}
	}
}

// captureMasterKey attaches to the running app and waits for the next key
// derivation (the caller must open a chat / database). Less reliable than
// restart mode, but non-disruptive.
func (e *V4Extractor) captureMasterKey(ctx context.Context, pid uint32, validate func([]byte) bool) (string, error) {
	drvPath, outPath, cleanup, err := writeScripts(captureAttach, map[string]string{"__PID__": itoa(pid)})
	if err != nil {
		return "", err
	}
	defer cleanup()

	cmd, err := runLLDB(ctx, drvPath)
	if err != nil {
		return "", err
	}
	defer killCmd(cmd)

	log.Info().Msg("debugger attached; open any chat in the app to let VX capture the key…")
	return pollForKey(ctx, outPath, validate)
}

// captureMasterKeyRestart arms a --waitfor breakpoint, then quits and relaunches
// the app so the key is derived at startup while attached. Deterministic.
func (e *V4Extractor) captureMasterKeyRestart(ctx context.Context, proc *model.Process, validate func([]byte) bool) (string, error) {
	if proc.ExePath == "" {
		return "", fmt.Errorf("unknown executable path; cannot restart the app")
	}
	name := filepath.Base(proc.ExePath)
	appPath := proc.ExePath
	if i := strings.Index(proc.ExePath, "/Contents/MacOS/"); i >= 0 {
		appPath = proc.ExePath[:i]
	}

	drvPath, outPath, cleanup, err := writeScripts(captureWaitfor, map[string]string{"__NAME__": name})
	if err != nil {
		return "", err
	}
	defer cleanup()

	cmd, err := runLLDB(ctx, drvPath)
	if err != nil {
		return "", err
	}
	defer killCmd(cmd)

	// Give lldb a moment to reach the --waitfor state before we restart the app.
	time.Sleep(3 * time.Second)

	log.Info().Msg("restarting the app to capture the key at startup…")
	_ = syscall.Kill(int(proc.PID), syscall.SIGTERM)
	for i := 0; i < 60; i++ {
		if syscall.Kill(int(proc.PID), 0) != nil {
			break // process gone
		}
		time.Sleep(500 * time.Millisecond)
	}
	time.Sleep(1 * time.Second)
	if err := exec.Command("open", appPath).Run(); err != nil {
		return "", fmt.Errorf("failed to relaunch app at %s: %w", appPath, err)
	}

	return pollForKey(ctx, outPath, validate)
}

func killCmd(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

func readCandidates(path string, seen map[string]bool) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return out
}

func itoa(u uint32) string {
	if u == 0 {
		return "0"
	}
	var b [10]byte
	i := len(b)
	for u > 0 {
		i--
		b[i] = byte('0' + u%10)
		u /= 10
	}
	return string(b[i:])
}
