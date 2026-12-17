package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	defaultServiceName = "qx2vmess-server"
	defaultUnitDir     = "/etc/systemd/system"
)

type serviceSpec struct {
	Name       string
	BinaryPath string
	UnitDir    string
	Config     config
}

func (s serviceSpec) unitPath() string {
	return filepath.Join(s.UnitDir, s.Name+".service")
}

type commandRunner func(name string, args ...string) error

func execRunner(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func checkSystemdPrivileges() error {
	if runtime.GOOS != "linux" {
		return errors.New("systemd service management is only supported on Linux")
	}
	if os.Geteuid() != 0 {
		return errors.New("must be run as root to manage the systemd service (try sudo)")
	}
	return nil
}

func validateServiceName(name string) error {
	if name == "" {
		return errors.New("service name must not be empty")
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("invalid service name %q", name)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.', r == '@':
		default:
			return fmt.Errorf("invalid service name %q: only letters, digits, '-', '_', '.', '@' are allowed", name)
		}
	}
	return nil
}

func newServiceSpec(cfg config, name, binary string) (serviceSpec, error) {
	if name == "" {
		name = defaultServiceName
	}
	name = strings.TrimSuffix(name, ".service")
	if err := validateServiceName(name); err != nil {
		return serviceSpec{}, err
	}
	if binary == "" {
		binary = filepath.Join("/usr/local/bin", name)
	}
	if !filepath.IsAbs(binary) {
		return serviceSpec{}, fmt.Errorf("-service-binary must be an absolute path, got %q", binary)
	}
	return serviceSpec{
		Name:       name,
		BinaryPath: binary,
		UnitDir:    defaultUnitDir,
		Config:     cfg,
	}, nil
}

func installSystemdCommand(cfg config, name, binary string, logger *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	spec, err := newServiceSpec(cfg, name, binary)
	if err != nil {
		return err
	}
	if err := checkSystemdPrivileges(); err != nil {
		return err
	}
	source, err := os.Executable()
	if err != nil {
		return fmt.Errorf("determining current executable path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		source = resolved
	}
	return installService(spec, source, execRunner, logger)
}

func uninstallSystemdCommand(name, binary string, logger *slog.Logger) error {
	spec, err := newServiceSpec(config{}, name, binary)
	if err != nil {
		return err
	}
	if err := checkSystemdPrivileges(); err != nil {
		return err
	}
	return uninstallService(spec, execRunner, logger)
}

func systemdQuoteArg(arg string) string {
	arg = strings.ReplaceAll(arg, `\`, `\\`)
	arg = strings.ReplaceAll(arg, `"`, `\"`)
	arg = strings.ReplaceAll(arg, "%", "%%")
	arg = strings.ReplaceAll(arg, "$", "$$")
	return `"` + arg + `"`
}

func renderUnitFile(spec serviceSpec) []byte {
	args := []string{
		spec.BinaryPath,
		"-listen", spec.Config.listen,
		"-upstream", spec.Config.upstream,
		"-user-agent", spec.Config.userAgent,
		"-cache-ttl", spec.Config.cacheTTL.String(),
		"-timeout", spec.Config.timeout.String(),
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = systemdQuoteArg(arg)
	}

	unit := fmt.Sprintf(`[Unit]
Description=qx2vmess subscription converter (%s)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=%s
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
`, spec.Name, strings.Join(quoted, " "))
	return []byte(unit)
}

func installService(spec serviceSpec, source string, run commandRunner, logger *slog.Logger) error {
	if err := os.MkdirAll(spec.UnitDir, 0o755); err != nil {
		return fmt.Errorf("creating unit directory %s: %w", spec.UnitDir, err)
	}
	if err := copyBinary(source, spec.BinaryPath); err != nil {
		return fmt.Errorf("installing binary to %s: %w", spec.BinaryPath, err)
	}
	if err := writeFileAtomic(spec.unitPath(), renderUnitFile(spec), 0o600); err != nil {
		return fmt.Errorf("writing unit file %s: %w", spec.unitPath(), err)
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := run("systemctl", "enable", spec.Name); err != nil {
		return err
	}
	if err := run("systemctl", "restart", spec.Name); err != nil {
		return err
	}
	logger.Info("systemd service installed", "name", spec.Name, "binary", spec.BinaryPath, "unit", spec.unitPath())
	return nil
}

func uninstallService(spec serviceSpec, run commandRunner, logger *slog.Logger) error {
	unitPath := spec.unitPath()
	if _, err := os.Stat(unitPath); err == nil {
		if err := run("systemctl", "disable", "--now", spec.Name); err != nil {
			return err
		}
		if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing unit file %s: %w", unitPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking unit file %s: %w", unitPath, err)
	}

	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := os.Remove(spec.BinaryPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing binary %s: %w", spec.BinaryPath, err)
	}
	logger.Info("systemd service uninstalled", "name", spec.Name, "unit", unitPath, "binary", spec.BinaryPath)
	return nil
}

func copyBinary(src, dst string) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	if dstInfo, err := os.Stat(dst); err == nil && os.SameFile(srcInfo, dstInfo) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
