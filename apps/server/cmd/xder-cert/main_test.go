package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/localcert"
)

func TestRunParsesFlagsAndSucceeds(t *testing.T) {
	var gotForce, gotQuiet bool
	calls := 0
	ensure := func(force, quiet bool) (localcert.Set, error) {
		calls++
		gotForce = force
		gotQuiet = quiet
		return localcert.Set{}, nil
	}
	var stderr bytes.Buffer
	if code := run([]string{"--force", "--quiet"}, &stderr, ensure); code != 0 {
		t.Fatalf("run() exit = %d, stderr=%q", code, stderr.String())
	}
	if calls != 1 || !gotForce || !gotQuiet {
		t.Fatalf("ensure call = %d, force=%v, quiet=%v", calls, gotForce, gotQuiet)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr = %q", stderr.String())
	}
}

func TestRunFailureReturnsNonZeroWithChineseError(t *testing.T) {
	ensure := func(force, quiet bool) (localcert.Set, error) {
		return localcert.Set{}, errors.New("disk exploded")
	}
	var stderr bytes.Buffer
	if code := run([]string{"--quiet"}, &stderr, ensure); code != 1 {
		t.Fatalf("run() exit = %d, want 1", code)
	}
	if message := stderr.String(); !strings.Contains(message, "证书设置失败") || !strings.Contains(message, "disk exploded") {
		t.Fatalf("stderr = %q", message)
	}
}

func TestRunRejectsUnknownFlagsAndPositionalArguments(t *testing.T) {
	ensure := func(force, quiet bool) (localcert.Set, error) {
		t.Fatal("ensure should not be called for invalid arguments")
		return localcert.Set{}, nil
	}
	for _, args := range [][]string{{"--unknown"}, {"extra"}} {
		var stderr bytes.Buffer
		if code := run(args, &stderr, ensure); code != 1 {
			t.Fatalf("run(%v) exit = %d, want 1", args, code)
		}
		if !strings.Contains(stderr.String(), "参数错误") && !strings.Contains(stderr.String(), "不支持的参数") {
			t.Fatalf("run(%v) stderr = %q", args, stderr.String())
		}
	}
}
