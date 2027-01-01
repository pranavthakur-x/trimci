package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRollbackRejectsDrift(t *testing.T) {
	dir := t.TempDir()
	args := []string{}
	for i, name := range []string{"before.yml", "applied.yml", "ci.yml"} {
		path := filepath.Join(dir, name)
		runner := "ubuntu-latest"
		if i > 0 {
			runner = "macos-latest"
		}
		if err := os.WriteFile(path, []byte("on: push\njobs:\n  ci:\n    runs-on: "+runner+"\n    steps: [{run: make}]\n"), 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, path)
	}
	cmd := newRollbackCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil || !strings.Contains(buf.String(), "+    runs-on: ubuntu-latest") {
		t.Fatal(err, buf.String())
	}
	if err := os.WriteFile(args[2], []byte("drift"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Execute(); err == nil {
		t.Fatal("accepted drift")
	}
}
