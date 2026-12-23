// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestVersion(t *testing.T) {
	r, w, err := os.Pipe()
	check(t, err)
	defer r.Close()
	stdout := os.Stdout
	os.Stdout = w
	err = run(t.Context(), []string{"--version"})
	os.Stdout = stdout
	check(t, err)
	check(t, w.Close())
	buf, err := io.ReadAll(r)
	check(t, err)
	if string(buf) != "ndx-pg-proxy "+version+"\n" || version == "" {
		t.Fatal(string(buf))
	}
}

func TestPrivateState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	check(t, os.Chmod(dir, 0700))
	check(t, save(path, state{}))
	first, err := os.Stat(path)
	check(t, err)
	check(t, save(path, state{Port: 1234}))
	second, err := os.Stat(path)
	check(t, err)
	if os.SameFile(first, second) || second.Mode().Perm() != 0600 {
		t.Fatal("state replacement")
	}
	args := []string{"serve", "--upstream", "127.0.0.1:5432", "--state", path}
	for _, tc := range []struct{ file, dir os.FileMode }{{0644, 0700}, {0600, 0755}, {0600, 0700}} {
		check(t, os.Chmod(dir, tc.dir))
		check(t, os.Chmod(path, tc.file))
		err := run(t.Context(), args)
		if err == nil || strings.Contains(err.Error(), "private state") != (tc.file != 0600 || tc.dir != 0700) {
			t.Fatal(tc, err)
		}
	}
	link := path + "-link"
	check(t, os.Symlink(path, link))
	args[len(args)-1] = link
	if err := run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "private state") {
		t.Fatal(err)
	}
}

func TestRejectExposedListener(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:15432", "[::]:15432", "192.0.2.1:15432", "unix:relative"} {
		err := run(t.Context(), []string{"connect", "--target", "db.site.ndx.internal", "--listen", addr, "--state", "absent"})
		if err == nil || !strings.Contains(err.Error(), "address") {
			t.Fatal(addr, err)
		}
	}
}
func TestPrivateSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pg.sock")
	l, err := listen("unix", path)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skip(err)
	}
	check(t, err)
	info, err := os.Stat(path)
	check(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	check(t, l.Close())
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestReconnect(t *testing.T) {
	attempts := 0
	rejected := errors.New("pin write failed")
	err := reconnect(t.Context(), func(receive func([][]byte) error) error {
		attempts++
		if attempts == 1 {
			return io.ErrUnexpectedEOF
		}
		return receive([][]byte{{1}})
	}, func([][]byte) error { return rejected }, time.Millisecond)
	if err != rejected || attempts != 2 {
		t.Fatal(err, attempts)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = reconnect(ctx, func(func([][]byte) error) error { cancel(); return io.EOF }, nil, time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestServiceFlags(t *testing.T) {
	for _, arg := range []string{"--port=65536", "--port=0", "--class=4", "--class=0", "--service=-bad", "--action=", "--max-conns=-1"} {
		err := run(t.Context(), []string{"serve", "--state", "absent", "--upstream", "[::1]:5432", arg})
		if err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatal(arg, err)
		}
	}
}
