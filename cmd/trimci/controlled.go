package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/trimci/trimci/internal/experiment"
)

func decodeOne(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func readInput(path string, dst any) error {
	raw, err := readBounded(path)
	if err != nil {
		return err
	}
	return decodeOne(raw, dst)
}
func newReconcileCmd() *cobra.Command {
	return &cobra.Command{Use: "reconcile <trial.json> <charges.json>", Short: "Reconcile itemized paired CI and model charges against a USD invoice total", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		var trial experiment.Trial
		var charges experiment.BillingExport
		if err := readInput(args[0], &trial); err != nil {
			return err
		}
		if err := readInput(args[1], &charges); err != nil {
			return err
		}
		result, err := experiment.Reconcile(trial, charges)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
}

type armOutput struct{ data bytes.Buffer }

func (o *armOutput) Write(data []byte) (int, error) {
	if o.data.Len()+len(data) > 16384 {
		return 0, errors.New("oversized arm response")
	}
	return o.data.Write(data)
}

// The operator supplies a trusted local executable separately from the plan.
// Pin the approved binary and schedule together. Never execute repository text.
func newTrialCmd() *cobra.Command {
	var approval string
	cmd := &cobra.Command{Use: "run-trial <schedule.json> <absolute-harness-path>", Short: "Review or run a paired experiment using an operator-supplied local harness", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if !filepath.IsAbs(args[1]) {
			return errors.New("absolute harness path required")
		}
		raw, err := readBounded(args[0])
		if err != nil {
			return err
		}
		var schedule experiment.Schedule
		if err = decodeOne(raw, &schedule); err != nil {
			return err
		}
		if err := schedule.Validate(); err != nil {
			return err
		}
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || info.Size() > 128<<20 {
			return errors.New("expected executable file up to 128 MiB")
		}
		hash := sha256.New()
		if _, err = io.Copy(hash, io.LimitReader(f, info.Size())); err != nil {
			return err
		}
		key := fmt.Sprintf("%x", sha256.Sum256(append(hash.Sum(nil), raw...)))
		if approval == "" {
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Review schedule and trusted harness before using --approve %s\n", key)
			return err
		}
		if approval != key {
			return errors.New("schedule or harness changed")
		}
		dir, err := os.MkdirTemp("", "trimci-trial-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		binary := filepath.Join(dir, "harness")
		if _, err = f.Seek(0, 0); err != nil {
			return err
		}
		out, err := os.OpenFile(binary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
		if err != nil {
			return err
		}
		hash.Reset()
		_, err = io.Copy(io.MultiWriter(hash, out), io.LimitReader(f, info.Size()))
		closeErr := out.Close()
		if err != nil || closeErr != nil || fmt.Sprintf("%x", sha256.Sum256(append(hash.Sum(nil), raw...))) != approval {
			return errors.New("could not pin harness")
		}
		run := func(ctx context.Context, probe, block, arm string) (experiment.Arm, error) {
			var result experiment.Arm
			var buf armOutput
			process := exec.CommandContext(ctx, binary, probe, block, arm)
			work, err := os.MkdirTemp(dir, "arm-*")
			if err != nil {
				return result, err
			}
			process.Dir = work
			process.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
			process.Stdout = &buf
			process.WaitDelay = time.Second
			if err := process.Run(); err != nil {
				return result, err
			}
			err = decodeOne(buf.data.Bytes(), &result)
			return result, err
		}
		record, runErr := experiment.Execute(cmd.Context(), schedule, run)
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(record); err != nil {
			return err
		}
		return runErr
	}}
	cmd.Flags().StringVar(&approval, "approve", "", "Exact reviewed schedule and harness digest")
	return cmd
}
