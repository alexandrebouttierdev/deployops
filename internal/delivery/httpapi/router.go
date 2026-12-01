// Package httpapi is the HTTP delivery layer of the DeployOps API. Gin is
// confined to this package: handlers translate requests into use case calls
// with a context.Context and never pass *gin.Context further.
package httpapi

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"deployops/internal/delivery/probe"
)

// Dependencies are the collaborators required to build the router.
type Dependencies struct {
	Logger *slog.Logger
	Probe  *probe.Handler
	// TrustedProxies lists the IPs/CIDRs allowed to set forwarding headers.
	TrustedProxies []string
}

// NewRouter assembles the HTTP handler of the API.
func NewRouter(deps Dependencies) (http.Handler, error) {
	gin.SetMode(gin.ReleaseMode)

	r := gin.New()
	r.HandleMethodNotAllowed = true
	if err := r.SetTrustedProxies(deps.TrustedProxies); err != nil {
		return nil, fmt.Errorf("set trusted proxies: %w", err)
	}

	r.Use(requestID(), accessLog(deps.Logger), recovery(deps.Logger))

	r.GET("/health", gin.WrapF(deps.Probe.Liveness))
	r.GET("/ready", gin.WrapF(deps.Probe.Readiness))

	r.NoRoute(func(c *gin.Context) {
		abortWithError(c, http.StatusNotFound, CodeNotFound, "Ressource introuvable.", nil)
	})
	r.NoMethod(func(c *gin.Context) {
		abortWithError(c, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "Méthode non autorisée.", nil)
	})

	return r, nil
}
