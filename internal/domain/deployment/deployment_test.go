package deployment

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

// TestTransitionMatrix pins every allowed transition: any change to the
// state machine must be deliberate.
func TestTransitionMatrix(t *testing.T) {
	allowed := map[[2]Status]bool{
		{Queued, Preparing}: true, {Queued, Failed}: true, {Queued, Cancelled}: true,
		{Preparing, Building}: true, {Preparing, Deploying}: true, {Preparing, Failed}: true, {Preparing, Cancelled}: true,
		{Building, Scanning}: true, {Building, Failed}: true, {Building, Cancelled}: true,
		{Scanning, Deploying}: true, {Scanning, Blocked}: true, {Scanning, Failed}: true, {Scanning, Cancelled}: true,
		{Deploying, Verifying}: true, {Deploying, Failed}: true, {Deploying, Cancelled}: true,
		{Verifying, Succeeded}: true, {Verifying, Failed}: true, {Verifying, Cancelled}: true,
	}
	for _, from := range Statuses {
		for _, to := range Statuses {
			if got := CanTransition(from, to); got != allowed[[2]Status{from, to}] {
				t.Errorf("CanTransition(%s, %s) = %v", from, to, got)
			}
		}
	}
	if CanTransition(Queued, "exploded") {
		t.Fatal("unknown target must be refused")
	}
}

func TestTerminalAndActive(t *testing.T) {
	for _, s := range []Status{Succeeded, Failed, Cancelled, Blocked} {
		if !s.Terminal() || s.Active() {
			t.Errorf("%s must be terminal and inactive", s)
		}
	}
	for _, s := range []Status{Preparing, Building, Scanning, Deploying, Verifying} {
		if s.Terminal() || !s.Active() {
			t.Errorf("%s must be active", s)
		}
	}
	if Queued.Terminal() || Queued.Active() {
		t.Fatal("queued is neither terminal nor active")
	}
}

func TestCheckTransition(t *testing.T) {
	if err := CheckTransition(Succeeded, Failed); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("CheckTransition = %v", err)
	}
	if err := CheckTransition(Queued, Preparing); err != nil {
		t.Fatal(err)
	}
}

func TestPlannedSteps(t *testing.T) {
	build := PlannedSteps(TriggerWebhook)
	if len(build) != len(Steps) {
		t.Fatalf("steps = %d", len(build))
	}
	for _, s := range build {
		if s.Status != StepPending {
			t.Errorf("build pipeline step %s = %s", s.Name, s.Status)
		}
	}
	redeploy := PlannedSteps(TriggerRedeploy)
	want := map[StepName]StepStatus{StepPrepare: StepPending, StepClone: StepSkipped, StepBuild: StepSkipped, StepScan: StepSkipped, StepDeploy: StepPending, StepVerify: StepPending}
	for _, s := range redeploy {
		if s.Status != want[s.Name] {
			t.Errorf("redeploy step %s = %s, want %s", s.Name, s.Status, want[s.Name])
		}
	}
	if (Deployment{Trigger: TriggerRedeploy}).NeedsBuild() || !(Deployment{Trigger: TriggerManual}).NeedsBuild() {
		t.Fatal("only redeploys skip the build")
	}
}

func TestImageNames(t *testing.T) {
	id := uuid.MustParse("1d3c8a9e-1111-4000-8000-0000000000bb")
	if got := ImageTag("mon-api", "6dcb09b5b57875f334f61aebed695e2e4193db5e", id); got != "deployops/mon-api:6dcb09b5b578-1d3c8a9e" {
		t.Fatalf("ImageTag = %q", got)
	}
	if got := ImageTag("mon-api", "abc", id); got != "deployops/mon-api:abc-1d3c8a9e" {
		t.Fatalf("short sha ImageTag = %q", got)
	}
	if got := PinnedImage("mon-api", "sha256:ff"); got != "deployops/mon-api@sha256:ff" {
		t.Fatalf("PinnedImage = %q", got)
	}
}

func TestFilterNormalize(t *testing.T) {
	if f := (Filter{PerPage: 1000}).Normalize(); f.Page != 1 || f.PerPage != MaxPerPage {
		t.Fatalf("Normalize = %+v", f)
	}
}
