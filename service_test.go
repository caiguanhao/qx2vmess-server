package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateServiceName(t *testing.T) {
	for _, name := range []string{"qx2vmess-server", "my_service.1", "foo@bar"} {
		if err := validateServiceName(name); err != nil {
			t.Errorf("validateServiceName(%q): %v", name, err)
		}
	}
	for _, name := range []string{"", "..", "../evil", "a/b", "has space", "a$b", "a%20b"} {
		if err := validateServiceName(name); err == nil {
			t.Errorf("validateServiceName(%q): expected error", name)
		}
	}
}

func TestNewServiceSpecDefaults(t *testing.T) {
	spec, err := newServiceSpec(config{}, "", "")
	if err != nil {
		t.Fatalf("newServiceSpec: %v", err)
	}
	if spec.Name != defaultServiceName {
		t.Errorf("Name = %q", spec.Name)
	}
	if spec.BinaryPath != "/usr/local/bin/qx2vmess-server" {
		t.Errorf("BinaryPath = %q", spec.BinaryPath)
	}
	if _, err := newServiceSpec(config{}, "custom", "relative/path"); err == nil {
		t.Error("expected error for relative binary path")
	}
}

func TestRenderUnitFile(t *testing.T) {
	spec := serviceSpec{
		Name:       "qx2vmess-server",
		BinaryPath: "/usr/local/bin/qx2vmess-server",
		Config: config{
			listen:    "127.0.0.1:18081",
			upstream:  "https://upstream.example.com/subscribe?token=abc&x=1",
			userAgent: DefaultUserAgent,
			cacheTTL:  10 * time.Minute,
			timeout:   15 * time.Second,
		},
	}
	unit := string(renderUnitFile(spec))

	if !strings.Contains(unit, `ExecStart="/usr/local/bin/qx2vmess-server"`) {
		t.Errorf("missing ExecStart binary:\n%s", unit)
	}
	if !strings.Contains(unit, `"-upstream" "https://upstream.example.com/subscribe?token=abc&x=1"`) {
		t.Errorf("missing upstream arg:\n%s", unit)
	}
	// systemd treats % as a specifier, so Quantumult%20X must be escaped.
	if !strings.Contains(unit, `"Quantumult%%20X/1.0"`) {
		t.Errorf("User-Agent percent not escaped:\n%s", unit)
	}
	if !strings.Contains(unit, `"-cache-ttl" "10m0s"`) {
		t.Errorf("missing cache-ttl arg:\n%s", unit)
	}
	if !strings.Contains(unit, "[Install]\nWantedBy=multi-user.target") {
		t.Errorf("missing install section:\n%s", unit)
	}
}

func TestInstallAndUninstallService(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source-bin")
	if err := os.WriteFile(source, []byte("fake-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	spec := serviceSpec{
		Name:       "qx2vmess-server",
		BinaryPath: filepath.Join(dir, "bin", "qx2vmess-server"),
		UnitDir:    filepath.Join(dir, "systemd"),
		Config: config{
			listen:    "127.0.0.1:18081",
			upstream:  "https://upstream.example.com/subscribe",
			userAgent: DefaultUserAgent,
			cacheTTL:  10 * time.Minute,
			timeout:   15 * time.Second,
		},
	}

	var calls []string
	run := func(name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	logger := testLogger()

	if err := installService(spec, source, run, logger); err != nil {
		t.Fatalf("installService: %v", err)
	}

	binInfo, err := os.Stat(spec.BinaryPath)
	if err != nil {
		t.Fatalf("installed binary missing: %v", err)
	}
	if binInfo.Mode().Perm() != 0o755 {
		t.Errorf("installed binary mode = %o, want 755", binInfo.Mode().Perm())
	}
	data, err := os.ReadFile(spec.BinaryPath)
	if err != nil || string(data) != "fake-binary" {
		t.Errorf("installed binary content = %q, err=%v", data, err)
	}

	unitInfo, err := os.Stat(spec.unitPath())
	if err != nil {
		t.Fatalf("unit file missing: %v", err)
	}
	if unitInfo.Mode().Perm() != 0o600 {
		t.Errorf("unit file mode = %o, want 600", unitInfo.Mode().Perm())
	}
	unit, err := os.ReadFile(spec.unitPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "ExecStart=") {
		t.Errorf("unit file missing ExecStart:\n%s", unit)
	}

	wantCalls := []string{
		"systemctl daemon-reload",
		"systemctl enable qx2vmess-server",
		"systemctl restart qx2vmess-server",
	}
	if strings.Join(calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("install calls =\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(wantCalls, "\n"))
	}

	if err := uninstallService(spec, run, logger); err != nil {
		t.Fatalf("uninstallService: %v", err)
	}
	if _, err := os.Stat(spec.unitPath()); !os.IsNotExist(err) {
		t.Errorf("unit file still exists: %v", err)
	}
	if _, err := os.Stat(spec.BinaryPath); !os.IsNotExist(err) {
		t.Errorf("binary still exists: %v", err)
	}
	wantAfter := append(wantCalls,
		"systemctl disable --now qx2vmess-server",
		"systemctl daemon-reload",
	)
	if strings.Join(calls, "\n") != strings.Join(wantAfter, "\n") {
		t.Errorf("uninstall calls =\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(wantAfter, "\n"))
	}
}

func TestUninstallWhenUnitMissing(t *testing.T) {
	dir := t.TempDir()
	spec := serviceSpec{
		Name:       "qx2vmess-server",
		BinaryPath: filepath.Join(dir, "qx2vmess-server"),
		UnitDir:    filepath.Join(dir, "systemd"),
	}
	if err := os.WriteFile(spec.BinaryPath, []byte("fake-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var calls []string
	run := func(name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	if err := uninstallService(spec, run, testLogger()); err != nil {
		t.Fatalf("uninstallService: %v", err)
	}
	if len(calls) != 1 || calls[0] != "systemctl daemon-reload" {
		t.Errorf("unexpected calls: %v", calls)
	}
	if _, err := os.Stat(spec.BinaryPath); !os.IsNotExist(err) {
		t.Errorf("binary still exists: %v", err)
	}
}
