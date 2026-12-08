package wiring

import (
	"context"

	"deployops/internal/infrastructure/docker"
	"deployops/internal/usecase/apps"
	"deployops/internal/usecase/routing"
)

// retirementRuntime stops a retired environment: its Traefik file, then its
// Compose project. Down keeps named volumes.
type retirementRuntime struct {
	routes *routing.Service
	engine docker.Client
}

func (r retirementRuntime) RemoveRoutes(ctx context.Context, project string) error {
	return r.routes.RemoveProject(ctx, project)
}

func (r retirementRuntime) StopProject(ctx context.Context, project string) error {
	return r.engine.Down(ctx, project, nil)
}

// RetirementRuntime adapts routing and Docker to the application use case.
func RetirementRuntime(routes *routing.Service, engine docker.Client) apps.Runtime {
	return retirementRuntime{routes: routes, engine: engine}
}
