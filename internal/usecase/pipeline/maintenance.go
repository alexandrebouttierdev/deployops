package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployops/internal/domain/deployment"
)

// ReconcileReport summarizes a reconciliation.
type ReconcileReport struct {
	Requeued    int
	Interrupted int
	Deliveries  int
}

// Reconcile repairs what a lost task or a Worker crash left behind
// (ADR-009, §26.8): queued deployments and accepted webhook deliveries are
// queued again (idempotent), active deployments without progress are
// marked failed.
func (s *Service) Reconcile(ctx context.Context) (ReconcileReport, error) {
	var rep ReconcileReport
	var errs []error
	now := s.now()

	queued, err := s.store.ListQueuedBefore(ctx, now.Add(-time.Minute))
	errs = append(errs, err)
	for _, id := range queued {
		if err := s.queue.EnqueueDeployment(ctx, id); err != nil {
			errs = append(errs, err)
			continue
		}
		rep.Requeued++
	}

	stale, err := s.store.ListStaleActive(ctx, now.Add(-s.opts.StaleAfter))
	errs = append(errs, err)
	for id, st := range stale {
		if err := s.markInterrupted(ctx, deployment.Deployment{ID: id, Status: st}); err != nil {
			errs = append(errs, err)
			continue
		}
		rep.Interrupted++
	}

	deliveries, err := s.store.ListUnprocessedDeliveries(ctx, now.Add(-time.Minute))
	errs = append(errs, err)
	for _, id := range deliveries {
		if err := s.queue.EnqueueDelivery(ctx, id); err != nil {
			errs = append(errs, err)
			continue
		}
		rep.Deliveries++
	}
	if rep != (ReconcileReport{}) {
		s.logger.InfoContext(ctx, "deployments reconciled", "requeued", rep.Requeued, "interrupted", rep.Interrupted, "deliveries", rep.Deliveries)
	}
	return rep, errors.Join(errs...)
}

// PruneReport summarizes a retention run.
type PruneReport struct {
	ImagesRemoved int
	ImagesKept    int
	LogLines      int64
	Findings      int64
	SBOMs         int
}

// Prune applies the retention policy (ADR-009, §26.7): images of
// deployops/* that are neither among the latest successful deployments of
// their environment nor in use are removed; old logs are deleted.
func (s *Service) Prune(ctx context.Context) (PruneReport, error) {
	var rep PruneReport
	keep, err := s.store.RetainedDigests(ctx, s.opts.ImageRetention)
	if err != nil {
		return rep, err
	}
	images, err := s.engine.Images(ctx, "deployops/*")
	if err != nil {
		return rep, err
	}
	var errs []error
	for _, img := range PlanPrune(images, keep, s.now().Add(-pruneGrace)) {
		// Never forced: an image used by a container is refused by Docker.
		if err := s.engine.RemoveImage(ctx, img.Repository+":"+img.Tag); err != nil {
			rep.ImagesKept++
			continue
		}
		rep.ImagesRemoved++
	}
	before := s.now().Add(-s.opts.LogRetention)
	n, err := s.store.DeleteLogsBefore(ctx, before)
	rep.LogLines = n
	errs = append(errs, err)
	// Findings and SBOMs follow the log retention (ADR-012).
	if s.security != nil {
		findings, paths, err := s.security.PruneBefore(ctx, before)
		rep.Findings = findings
		errs = append(errs, err)
		for _, p := range paths {
			if !strings.HasPrefix(p, "reports/") || strings.Contains(p, "..") {
				continue
			}
			if err := os.RemoveAll(filepath.Join(s.opts.DataDir, filepath.Dir(filepath.FromSlash(p)))); err == nil {
				rep.SBOMs++
			} else {
				errs = append(errs, err)
			}
		}
	}
	s.logger.InfoContext(ctx, "retention applied", "images_removed", rep.ImagesRemoved, "images_in_use", rep.ImagesKept,
		"log_lines_deleted", rep.LogLines, "findings_deleted", rep.Findings, "sboms_deleted", rep.SBOMs)
	return rep, errors.Join(errs...)
}

// PrunableImage is a tagged image selected for removal.
type PrunableImage struct {
	Repository string
	Tag        string
	ID         string
}

// pruneGrace protects images built recently: their deployment may not
// have recorded them yet.
const pruneGrace = time.Hour

// PlanPrune returns the tagged deployops/* images whose ID is not retained
// and that were created before notAfter (an unknown date is kept).
func PlanPrune(images []Image, keep map[string]bool, notAfter time.Time) []PrunableImage {
	var out []PrunableImage
	for _, img := range images {
		if keep[img.ID] || img.Created.IsZero() || img.Created.After(notAfter) {
			continue
		}
		repo, tag, ok := strings.Cut(img.Ref, ":")
		if !ok || tag == "" || tag == "<none>" || !strings.HasPrefix(repo, "deployops/") {
			continue
		}
		out = append(out, PrunableImage{Repository: repo, Tag: tag, ID: img.ID})
	}
	return out
}
