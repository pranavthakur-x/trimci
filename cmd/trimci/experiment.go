package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/trimci/trimci/internal/experiment"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/patcher"
)

func readBounded(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (2<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 2<<20 {
		return nil, errors.New("input exceeds 2 MiB")
	}
	return raw, nil
}

func newMeasureCmd() *cobra.Command {
	return &cobra.Command{Use: "measure <trial.json>", Short: "Evaluate a controlled, lower-is-better paired experiment", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		var trial experiment.Trial
		if err := readInput(args[0], &trial); err != nil {
			return err
		}
		outcome, err := experiment.Evaluate(trial)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(outcome)
	}}
}

// Output a local proposal only. A new review must authorize any write.
func newRollbackCmd() *cobra.Command {
	return &cobra.Command{Use: "rollback-diff <known-good.yml> <applied.yml> <current.yml>", Short: "Preview the exact inverse workflow change if the current file has not drifted", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
		var files [3][]byte
		path := filepath.Base(args[2])
		if strings.ContainsAny(path, "\r\n\t") || !(strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".yaml")) {
			return errors.New("invalid workflow filename")
		}
		for i, arg := range args {
			data, err := readBounded(arg)
			if err != nil {
				return err
			}
			files[i] = data
		}
		if !bytes.Equal(files[1], files[2]) {
			return errors.New("workflow changed since intervention, new review required")
		}
		if bytes.Equal(files[0], files[2]) {
			return errors.New("no rollback needed")
		}
		if _, err := firewall.ParseScenarioWorkflow(cmd.Context(), path, files[0]); err != nil {
			return err
		}
		diff, _ := patcher.BuildUnifiedDiff(".github/workflows/"+path, files[2], files[0])
		_, err := fmt.Fprint(cmd.OutOrStdout(), diff)
		return err
	}}
}
