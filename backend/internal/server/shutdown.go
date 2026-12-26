package server

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/config"
)

// jobsGrace is the part of a shutdown that takes total (config.ShutdownTimeout)
// which the jobs in hand get to finish or be put back in the queue: three
// quarters. The rest is for closing what they used.
func jobsGrace(total time.Duration) time.Duration {
	if total <= 0 {
		total = config.DefaultShutdownTimeout
	}
	return total * 3 / 4
}

// shutdown closes everything the server started, in at most
// config.ShutdownTimeout.
//
// ⚠⚠ Whoever stopped the server kills it when its own patience ends (Docker
// after 10 seconds), so every step has a limit: one that hangs, on a network
// share that has stopped answering for instance, is left behind and the next
// one runs. The jobs stop beside the HTTP server, not after it: a download
// that goes on would otherwise use up the time they need.
func (s *Server) shutdown() {
	total := s.cfg.ShutdownTimeout
	if total <= 0 {
		total = config.DefaultShutdownTimeout
	}
	start := time.Now()
	slog.Info("shutting down", slog.Duration("at_most", total))
	jobs := start.Add(jobsGrace(total))
	// The last tenth is the database's, whatever hangs before it.
	last := start.Add(total)
	rest := last.Add(-total / 10)

	var wg sync.WaitGroup
	beside := func(name string, fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A little more than the jobs' own limit, so that they get to
			// write down where they are.
			runUntil(jobs.Add(total/20), name, fn)
		}()
	}
	beside("http", func() {
		ctx, cancel := context.WithTimeout(context.Background(), jobsGrace(total)/2)
		defer cancel()
		if s.srv.Shutdown(ctx) != nil {
			_ = s.srv.Close()
		}
	})
	if s.ops != nil {
		beside("jobs", s.ops.Stop)
	}
	if s.sftp != nil {
		beside("sftp", func() { _ = s.sftp.Close() })
	}
	if s.ftps != nil {
		beside("ftps", func() { _ = s.ftps.Close() })
	}
	if s.nfs != nil {
		beside("nfs", func() { _ = s.nfs.Close() })
	}
	wg.Wait()

	step := func(name string, fn func()) { runUntil(rest, name, fn) }
	// Only now: the jobs above run apps, and work on the storages that storage
	// plugins and the office engine serve.
	if s.plugins != nil {
		step("storage plugins", s.plugins.Shutdown)
	}
	if s.appPlugins != nil {
		step("apps", func() { s.appPlugins.Close(context.Background()) })
	}
	if s.officeRunner != nil {
		step("office engine", func() { s.officeRunner.Close() })
	}
	step("scans", s.worker.Stop)
	// The settling of an older version's app records stops between two places
	// once the server's context is done; it must not meet a closed driver or
	// database on its way out.
	if s.stateSettler != nil && !s.stateSettler.Wait(max(0, time.Until(rest))) {
		slog.Warn("apps: settling the per-file records of an older version did not stop in time")
	}
	// The replication fan-outs in flight record their failures in the
	// database: they finish (or are given up on) before it closes.
	if s.drivers != nil {
		step("storages", func() { s.drivers.stopAll(max(0, time.Until(rest))) })
	}
	if s.qpool != nil {
		step("background work", s.qpool.Stop)
	}
	if s.contentPool != nil {
		step("content index", s.contentPool.Stop)
	}
	if s.ocrPool != nil {
		step("text recognition", s.ocrPool.Stop)
	}
	if s.aiSearch != nil {
		step("ai search", s.aiSearch.Stop)
	}
	if s.queue != nil {
		step("queue", func() { _ = s.queue.Close() })
	}
	if s.replicaCron != nil {
		step("replication schedule", func() { s.replicaCron.Stop() })
	}
	if s.replicaSvc != nil {
		step("replication", func() { s.replicaSvc.Stop() })
	}
	if s.notify != nil {
		step("notifications", func() { s.notify.Stop() })
	}
	if s.idx != nil {
		step("search index", func() { _ = s.idx.Close() })
	}
	// After everything that writes a file has stopped: its last rows are
	// written before the database closes.
	runUntil(last.Add(-total/20), "activity", s.activity.Close)
	runUntil(last, "database", func() { _ = s.sqlDB.Close() })
	slog.Info("shut down", slog.Duration("took", time.Since(start).Round(time.Millisecond)))
}

// runUntil runs fn and waits for it until end, a moment at least: past it fn is
// left running behind, and said.
func runUntil(end time.Time, name string, fn func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	t := time.NewTimer(max(20*time.Millisecond, time.Until(end)))
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		slog.Warn("shutdown: a step did not end in time and is left behind", slog.String("step", name))
	}
}
