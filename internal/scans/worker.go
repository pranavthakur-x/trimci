package scans

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/trimci/trimci/internal/obs"
)

var (
	ErrUnavailable = errors.New("public repository unavailable")
	ErrUpstream    = errors.New("GitHub public API unavailable")
)

type Reader interface {
	Collect(context.Context, Scan, func(Progress) error) (Progress, error)
}

type Worker struct {
	Store      Store
	Reader     Reader
	Authorized func(context.Context, Scan) bool
}

func (w Worker) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			scan, err := w.Store.Claim(ctx)
			if err == nil {
				err = w.process(ctx, scan)
			}
			if err != nil && !errors.Is(err, ErrMissing) && !errors.Is(err, ErrLease) && ctx.Err() == nil {
				obs.Logger(ctx).Error("public scan worker failed", slog.String("scan_id", scan.ID))
			}
			timer.Reset(time.Second)
		}
	}
}

func (w Worker) process(parent context.Context, s Scan) (err error) {
	ctx, span := obs.StartSpan(parent, "scans.Worker.process", slog.String("scan_id", s.ID), slog.Int("generation", s.Generation))
	defer span.End(&err)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	defer func() {
		if recover() != nil {
			s.State = Failed
			s.Progress = Progress{Message: "Scan stopped unexpectedly. Start a new scan."}
			err = errors.Join(errors.New("public scan panic"), w.Store.Save(parent, s))
		}
	}()
	if s.Generation > 3 || !w.Authorized(ctx, s) {
		s.State = Failed
		s.Progress = Progress{Message: "Scan expired or access changed."}
		return w.Store.Save(parent, s)
	}
	s.Stage = "validating"
	s.Message = ""
	s.RetryAt = nil
	if err = w.Store.Save(ctx, s); err != nil {
		return err
	}
	progress, scanErr := w.Reader.Collect(ctx, s, func(p Progress) error {
		s.Progress = p
		return w.Store.Save(ctx, s)
	})
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(scanErr, ErrLease) {
		return scanErr
	}
	s.Progress = progress
	switch {
	case !w.Authorized(parent, s), errors.Is(scanErr, ErrUnavailable):
		s.State = Failed
		s.Progress = Progress{Message: "Repository unavailable. Check the name or connect private repositories through the GitHub App."}
	case errors.Is(scanErr, ErrUpstream) && s.RetryAt != nil && s.Generation < 3 && s.RetryAt.Before(s.Created.Add(24*time.Hour)):
		s.State = Queued
		s.Stage = "waiting for GitHub quota"
		s.Message = "The scan will resume automatically after the GitHub API limit resets."
		scanErr = nil
	case scanErr != nil:
		s.State = Failed
		s.Progress = Progress{Message: "GitHub could not complete the scan. Check public access and API limits, then retry."}
	case progress.Message != "":
		s.State = Partial
	default:
		s.State = Complete
	}
	span.AddAttr(slog.String("state", string(s.State)), slog.Int("attempts", s.Attempts))
	return errors.Join(scanErr, w.Store.Save(parent, s))
}
