package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/service"
)

func TestSuspectExecutable(t *testing.T) {
	for p, want := range map[string]bool{
		"/usr/local/bin/keyhole":                    false,
		"/home/u/go/bin/keyhole":                    false,
		"/tmp/go-build123/b001/exe/keyhole":         true,
		"/home/u/.cache/go-build/ab/keyhole":        true,
		filepath.Join(os.TempDir(), "x", "keyhole"): true,
	} {
		if got := suspectExecutable(p); got != want {
			t.Errorf("suspectExecutable(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestServiceCommands(t *testing.T) {
	prevI, prevU, prevS, prevE := serviceInstall, serviceUninstall, serviceStatus, serviceExecutable
	t.Cleanup(func() {
		serviceInstall, serviceUninstall, serviceStatus, serviceExecutable = prevI, prevU, prevS, prevE
	})
	var calls []string
	serviceExecutable = func() (string, error) { return "/tmp/go-build1/keyhole", nil }
	serviceInstall = func(exe string, o service.Options) error {
		calls = append(calls, "install "+exe)
		if o.Hint == nil {
			t.Error("Hint writer not set")
		}
		return nil
	}
	serviceUninstall = func(o service.Options) error {
		calls = append(calls, "uninstall")
		if o.Hint == nil {
			t.Error("uninstall: Hint writer not set")
		}
		return nil
	}
	serviceStatus = func(service.Options) (string, error) { return "keyhole.service: active\n", nil }

	run := func(args ...string) (string, string, error) {
		var out, errb bytes.Buffer
		cmd := newRootCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), errb.String(), err
	}
	_, errOut, err := run("service", "install")
	if err != nil || !strings.Contains(errOut, "go run") {
		t.Errorf("install: err=%v stderr=%q (want go run warning)", err, errOut)
	}
	if _, _, err := run("service", "uninstall", "-q"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run("service", "status")
	if err != nil || out != "keyhole.service: active\n" {
		t.Errorf("status: %q %v", out, err)
	}
	if got := strings.Join(calls, "|"); got != "install /tmp/go-build1/keyhole|uninstall" {
		t.Errorf("calls = %q", got)
	}

	serviceInstall = func(string, service.Options) error { return errors.ErrUnsupported }
	if _, _, err := run("service", "install"); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("err = %v", err)
	}
}
