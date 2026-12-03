package pipeline

import (
	"context"
	"fmt"
	"time"

	"deployops/internal/domain/deployment"
	"deployops/internal/domain/notification"
)

// Notifier publishes notification events (ADR-013). Publishing never
// fails the pipeline.
type Notifier interface {
	Publish(ctx context.Context, e notification.Event)
}

// notifyOutcome publishes the final state of a deployment: succeeded,
// failed or blocked (cancellations are not notified).
func (s *Service) notifyOutcome(ctx context.Context, d deployment.Deployment) {
	if s.notifier == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	cur, err := s.store.Get(ctx, d.ID)
	if err != nil {
		s.logger.WarnContext(ctx, "deployment outcome not notified", "deployment_id", d.ID, "error", err)
		return
	}
	var typ notification.EventType
	var verb string
	switch cur.Status {
	case deployment.Succeeded:
		typ, verb = notification.DeploymentSucceeded, "réussi"
	case deployment.Failed:
		typ, verb = notification.DeploymentFailed, "échoué"
	case deployment.Blocked:
		typ, verb = notification.DeploymentBlocked, "bloqué"
	default:
		return
	}
	name := cur.ApplicationID.String()
	if app, err := s.apps.GetApplication(ctx, cur.ApplicationID); err == nil {
		name = app.Name
	}
	commit := cur.CommitSHA
	if len(commit) > 12 {
		commit = commit[:12]
	}
	text := fmt.Sprintf("Application %s, environnement %s", name, cur.Environment)
	if cur.Branch != "" {
		text += fmt.Sprintf(", branche %s", cur.Branch)
	}
	if commit != "" {
		text += fmt.Sprintf(", commit %s", commit)
	}
	text += "."
	// Summaries are written by the pipeline and contain no secret
	// (ADR-009, ADR-012).
	if cur.ErrorSummary != "" && cur.Status != deployment.Succeeded {
		text += "\n" + cur.ErrorSummary
	}
	s.notifier.Publish(ctx, notification.Event{
		Type:     typ,
		Title:    fmt.Sprintf("Déploiement %s : %s (%s)", verb, name, cur.Environment),
		Text:     text,
		Link:     "/deployments/" + cur.ID.String(),
		DedupKey: string(typ) + ":" + cur.ID.String(),
	})
}
