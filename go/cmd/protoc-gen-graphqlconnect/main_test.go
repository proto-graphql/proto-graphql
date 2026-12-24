package main

import (
	"strings"
	"testing"
)

func TestRunRejectsExtraArguments(t *testing.T) {
	err := run([]string{"extra"}, strings.NewReader(""), nil)
	if err == nil {
		t.Fatal("run() error = nil, want error")
	}
	want := `unknown argument "extra" (this program should be run by protoc, not directly)`
	if err.Error() != want {
		t.Errorf("run() error = %q, want %q", err.Error(), want)
	}
}
