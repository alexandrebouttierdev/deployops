package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"deployops/internal/domain/notification"
)

type fakeNotifier struct{ events []notification.Event }

func (n *fakeNotifier) Publish(_ context.Context, e notification.Event) {
	n.events = append(n.events, e)
}

func TestDeploymentOutcomesAreNotified(t *testing.T) {
	f := newFixture(t)
	n := &fakeNotifier{}
	f.svc.notifier = n

	ok := f.manual(t)
	_ = f.svc.Run(context.Background(), ok.ID)
	f.engine.buildErr = errors.New("exit status 1")
	ko := f.manual(t)
	_ = f.svc.Run(context.Background(), ko.ID)
	// Replays notify nothing more.
	_ = f.svc.Run(context.Background(), ko.ID)

	if len(n.events) != 2 {
		t.Fatalf("events %+v", n.events)
	}
	s, fl := n.events[0], n.events[1]
	if s.Type != notification.DeploymentSucceeded || s.Title != "Déploiement réussi : API (production)" ||
		s.Link != "/deployments/"+ok.ID.String() || s.DedupKey != "deployment.succeeded:"+ok.ID.String() ||
		!strings.Contains(s.Text, "commit 6dcb09b5b578") {
		t.Fatalf("success %+v", s)
	}
	if fl.Type != notification.DeploymentFailed || !strings.Contains(fl.Text, "build de l'image a échoué") {
		t.Fatalf("failure %+v", fl)
	}
	for _, e := range n.events {
		if strings.Contains(e.Text, gitToken) || strings.Contains(e.Text, secretVal) {
			t.Fatal("secret in a notification")
		}
	}
}
